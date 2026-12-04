package replay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	replyLimit = 2 * time.Minute
	stopLimit  = 10 * time.Second
	// WallStartEnv fixes the worker's wall clock at start (epoch ms).
	WallStartEnv = "REPLAY_WALL_START_MS"
	// CrashLine is what the Go worker writes on fd 4 before it exits for --crash-after-flush.
	CrashLine = "crash"
)

// Worker is a worker process driven over the clock protocol: commands on its fd 3, replies on its fd 4,
// one line each. Env REPLAY_WALL_START_MS fixes the wall clock at start. `advance <ms>` steps the clock:
// repeatedly take the earliest interval callback due at or before now+ms (ties in registration order), set
// the clock to its due instant, run it and wait for it to finish (old worker: await a returned thenable;
// Go worker: callbacks run serialised on the worker goroutine), so each callback sees Date.now() == its own
// due instant and callbacks never overlap. Then the clock is set to now+ms and the worker replies
// `ok <wallMs>`. The Go worker also flushes its writer queue before replying; the old worker flushes it in
// its next stream loop iteration, which the harness waits for (LoopPassed) before its quiet check.
type Worker struct {
	cmd      *exec.Cmd
	toChild  *os.File
	replies  chan string
	done     chan struct{}
	readDone chan struct{}
	mu       sync.Mutex
	exitErr  error
	crashed  bool
	// Wall is the worker's wall clock after the last reply.
	Wall int64
}

// StartWorker starts cmd (stdout and stderr go to ours) with its wall clock at wallStart.
func StartWorker(cmd *exec.Cmd, wallStart int64) (*Worker, error) {
	cmdR, cmdW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	repR, repW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{cmdR, repW} // fd 3, fd 4
	cmd.Env = append(cmd.Env, WallStartEnv+"="+strconv.FormatInt(wallStart, 10))
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // `go run` children get the signal too
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start worker: %w", err)
	}
	_ = cmdR.Close()
	_ = repW.Close()
	w := &Worker{
		cmd: cmd, toChild: cmdW, replies: make(chan string), done: make(chan struct{}), readDone: make(chan struct{}),
		Wall: wallStart,
	}
	go func() {
		defer close(w.readDone)
		sc := bufio.NewScanner(repR)
		for sc.Scan() {
			if sc.Text() == CrashLine {
				w.mu.Lock()
				w.crashed = true
				w.mu.Unlock()
				continue
			}
			w.replies <- sc.Text()
		}
		_ = repR.Close()
	}()
	go func() {
		err := cmd.Wait()
		w.mu.Lock()
		w.exitErr = fmt.Errorf("worker berhenti: %v", err)
		w.mu.Unlock()
		close(w.done)
	}()
	return w, nil
}

// Alive is nil while the worker runs.
func (w *Worker) Alive() error {
	select {
	case <-w.done:
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.exitErr
	default:
		return nil
	}
}

// Crashed is true when the worker wrote CrashLine on fd 4 (--crash-after-flush). Call it once Alive failed: it waits
// up to 10 s for fd 4 to close, because the exit and the last line arrive on different goroutines.
func (w *Worker) Crashed() bool {
	select {
	case <-w.readDone:
	case <-time.After(stopLimit):
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.crashed
}

// Advance moves the worker's wall clock forward by ms and waits for `ok <wallMs>`.
func (w *Worker) Advance(ms int64) error {
	if ms < 0 {
		return fmt.Errorf("jam mundur %d ms", ms)
	}
	if _, err := fmt.Fprintf(w.toChild, "advance %d\n", ms); err != nil {
		return fmt.Errorf("kirim advance: %w", err)
	}
	select {
	case r := <-w.replies:
		wall, ok := strings.CutPrefix(r, "ok ")
		v, err := strconv.ParseInt(wall, 10, 64)
		if !ok || err != nil {
			return fmt.Errorf("balasan clock tidak dikenal: %q", r)
		}
		if v != w.Wall+ms {
			return fmt.Errorf("jam worker %d, harusnya %d", v, w.Wall+ms)
		}
		w.Wall = v
		return nil
	case <-w.done:
		return w.Alive()
	case <-time.After(replyLimit):
		return errors.New("worker tidak membalas advance dalam " + replyLimit.String())
	}
}

// WaitReady waits until the worker listens on cmd:worker and has written worker:state once. The old worker
// writes it after its first empty read (1 s BLOCK); that read also switches it to live mode, so the first
// chunk is processed live like every later one.
func WaitReady(ctx context.Context, rdb *redis.Client, alive func() error) error {
	return pollUntil(ctx, alive, "worker belum siap", func() (bool, error) {
		subs, err := rdb.PubSubNumSub(ctx, realtime.ChannelWorkerCommand).Result()
		if err != nil {
			return false, err
		}
		n, err := rdb.Exists(ctx, realtime.KeyWorkerState).Result()
		return subs[realtime.ChannelWorkerCommand] > 0 && n == 1, err
	})
}

const (
	quietPolls = 3
	quietEvery = 50 * time.Millisecond
	// WorkerApp is the application_name of the worker's Postgres connections.
	WorkerApp = "fms-worker"
)

// Quiesce waits for 3 consecutive polls 50 ms apart with no non-idle Postgres connection of the worker on
// database db and no Redis command besides the polls themselves (each INFO adds 1 to the next reading).
// The old worker answers `advance` before its timer callbacks finish their async work, so this is the
// harness's only way to know it is done.
func Quiesce(ctx context.Context, rdb *redis.Client, conn *pgx.Conn, db string, alive func() error) error {
	quiet, last := 0, int64(-1)
	return pollUntil(ctx, alive, "worker tidak diam", func() (bool, error) {
		time.Sleep(quietEvery)
		info, err := rdb.Info(ctx, "stats").Result()
		if err != nil {
			return false, fmt.Errorf("redis INFO: %w", err)
		}
		n, err := commandsProcessed(info)
		if err != nil {
			return false, err
		}
		var busy int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = $1 AND application_name = $2 AND state <> 'idle'`, db, WorkerApp).Scan(&busy); err != nil {
			return false, fmt.Errorf("postgres pg_stat_activity: %w", err)
		}
		if last >= 0 && n-last <= 1 && busy == 0 {
			quiet++
		} else {
			quiet = 0
		}
		last = n
		return quiet >= quietPolls, nil
	})
}

// ReadGroupCalls is how many XREADGROUP calls the replay Redis has served (INFO commandstats).
func ReadGroupCalls(ctx context.Context, rdb *redis.Client) (int64, error) {
	info, err := rdb.Info(ctx, "commandstats").Result()
	if err != nil {
		return 0, fmt.Errorf("redis INFO commandstats: %w", err)
	}
	return xreadgroupCalls(info)
}

// LoopPassed waits until XREADGROUP calls reach from+2: the old worker's stream loop finished an iteration
// that started after the advance, and every iteration flushes the writer queue that timer callbacks filled
// (dispatch suggestion, offline). Without it the queue flushes up to 1 s later (BLOCK 1000), maybe after
// the quiet check.
func LoopPassed(ctx context.Context, rdb *redis.Client, from int64, alive func() error) error {
	return pollUntil(ctx, alive, "loop worker tidak jalan lagi", func() (bool, error) {
		n, err := ReadGroupCalls(ctx, rdb)
		return n >= from+loopCalls, err
	})
}

const loopCalls = 2

func xreadgroupCalls(info string) (int64, error) {
	for l := range strings.SplitSeq(info, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "cmdstat_xreadgroup:calls=")
		if !ok {
			continue
		}
		n, _, _ := strings.Cut(v, ",")
		return strconv.ParseInt(n, 10, 64)
	}
	return 0, nil // no XREADGROUP served yet
}

func commandsProcessed(info string) (int64, error) {
	for l := range strings.SplitSeq(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "total_commands_processed:"); ok {
			return strconv.ParseInt(v, 10, 64)
		}
	}
	return 0, errors.New("INFO stats tanpa total_commands_processed")
}

// Stop sends SIGTERM to the worker's process group and kills it after 10 s.
func (w *Worker) Stop() {
	_ = w.toChild.Close()
	pgid := -w.cmd.Process.Pid
	_ = syscall.Kill(pgid, syscall.SIGTERM)
	select {
	case <-w.done:
	case <-time.After(stopLimit):
		_ = syscall.Kill(pgid, syscall.SIGKILL)
		<-w.done
	}
}
