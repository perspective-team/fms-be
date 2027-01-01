package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// workerLockClass is the first half of the Postgres advisory lock that lets one worker per site consume the streams
	// ("fmsw"); the second half is the schema of the site, all sites share one database.
	workerLockClass int32 = 0x666d7377
	// lockAppName is the application_name of the lock connection (not fms-worker: the replay harness waits for the
	// worker's pool connections to be idle and must not count the lock pings).
	lockAppName    = "fms-worker-lock"
	lockPingEvery  = time.Second
	lockOpTimeout  = 5 * time.Second
	applicationKey = "application_name"
)

// ErrLockLost means the connection holding the advisory lock died; another worker may take over, so this one stops.
var ErrLockLost = errors.New("worker: koneksi kunci worker putus, berhenti supaya tidak ada dua worker")

// AcquireLock takes the worker advisory lock on its own connection, trying again every retry while another worker
// holds it (logged once as standby). lost closes when the lock connection fails a ping; release unlocks and closes.
func AcquireLock(ctx context.Context, databaseURL string, retry time.Duration, log *slog.Logger) (lost <-chan struct{}, release func(), err error) {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, nil, errors.New("worker: DATABASE_URL tidak valid") // the cause repeats the URL with its password
	}
	cfg.RuntimeParams[applicationKey] = lockAppName
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("worker: koneksi kunci: %w", err)
	}
	closeConn := func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockOpTimeout)
		defer cancel()
		_ = conn.Close(cctx)
	}
	for standby := false; ; {
		ok, err := tryLock(ctx, conn)
		if err != nil {
			closeConn()
			return nil, nil, err
		}
		if ok {
			break
		}
		if !standby {
			log.Info("standby: worker lain memegang kunci, dicoba lagi", "retry", retry.String())
			standby = true
		}
		select {
		case <-ctx.Done():
			closeConn()
			return nil, nil, ctx.Err()
		case <-time.After(retry):
		}
	}
	lostCh := make(chan struct{})
	pingCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(lockPingEvery)
		defer tk.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-tk.C:
				c, cancel := context.WithTimeout(pingCtx, lockOpTimeout)
				err := conn.Ping(c)
				cancel()
				if err != nil && pingCtx.Err() == nil {
					log.Error("koneksi kunci worker putus", "err", err)
					close(lostCh)
					return
				}
			}
		}
	}()
	release = func() {
		stop()
		<-done
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockOpTimeout)
		defer cancel()
		_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1, hashtext(current_schema()))`, workerLockClass)
		_ = conn.Close(c)
	}
	return lostCh, release, nil
}

func tryLock(ctx context.Context, conn *pgx.Conn) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, lockOpTimeout)
	defer cancel()
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, hashtext(current_schema()))`, workerLockClass).Scan(&ok); err != nil {
		return false, fmt.Errorf("worker: ambil kunci: %w", err)
	}
	return ok, nil
}
