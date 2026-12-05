package auth

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Login rules of A:server/modules/auth/auth.service.ts.
const (
	rateWindow = 300 * time.Second // WINDOW_S
	maxPerIP   = 8                 // MAX_PER_IP: per username and IP
	maxPerUser = 20                // MAX_PER_USER: per username, whatever the IP
	// rateLimitTimeout stands in for readyRedis(): a Redis that does not answer skips the limit instead of holding
	// the login.
	rateLimitTimeout = 300 * time.Millisecond
	// dummyCost is the cost of the hash compared when the user does not exist (bcrypt.hashSync(_, 10)), so the
	// answer takes as long as for a real user.
	dummyCost = 10
	uaMax     = 300 // ua.slice(0, 300)
	userMax   = 64  // username.slice(0, 64) in the failure row
)

// Audit actions and failure reasons (LoginFailReason).
const (
	actionLogin       = "login"
	actionLoginFailed = "login_failed"
	actionLogout      = "logout"

	reasonUnknownUser   = "unknown_user"
	reasonWrongPassword = "wrong_password"
	reasonInactive      = "inactive"
	reasonRateLimited   = "rate_limited"
)

// LoginUser is what a successful login returns (Pick<UserRow, 'id' | 'fullName' | 'role'>).
type LoginUser struct {
	ID, FullName, Role string
}

// Service is the control room login (old auth.service). Safe for concurrent use.
type Service struct {
	pool      *pgxpool.Pool
	rdb       redis.Cmdable
	dummyHash func() []byte
}

// NewService builds the login service. The dummy hash is made on first use, like getDummyHash.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb, dummyHash: sync.OnceValue(func() []byte {
		h, _ := bcrypt.GenerateFromPassword([]byte("tidak-dipakai"), dummyCost) // fails only over 72 bytes
		return h
	})}
}

// auditMeta is `meta` of login (auth.service.ts:73); failData adds username and reason (:75). The column is jsonb,
// so the key order is not kept anyway.
type auditMeta struct {
	IP string `json:"ip"`
	UA string `json:"ua"`
}

type failData struct {
	IP       string `json:"ip"`
	UA       string `json:"ua"`
	Username string `json:"username"`
	Reason   string `json:"reason"`
}

// Login is old login: rate limit (per user first, then per user and IP), then the password. Every failure writes
// a login_failed row (an audit failure there is only logged); the success row is not optional, like the old await.
func (s *Service) Login(ctx context.Context, username, password, ip, ua string) (LoginUser, error) {
	username = strings.ToLower(username) // shortcut: Go and JS lower-case a few letters (İ) differently, usernames are ASCII
	ua = jsstr.Slice(ua, uaMax)
	fail := func(actor *string, reason string) {
		s.auditSafe(ctx, actor, actionLoginFailed, failData{IP: ip, UA: ua, Username: jsstr.Slice(username, userMax), Reason: reason})
	}
	userKey, ipKey := realtime.KeyLoginRateLimit(username), realtime.KeyLoginRateLimitIP(username, ip)
	for _, rl := range []struct {
		key string
		max int64
	}{{userKey, maxPerUser}, {ipKey, maxPerIP}} {
		if e := s.checkRateLimit(ctx, rl.key, rl.max); e != nil {
			fail(nil, reasonRateLimited)
			return LoginUser{}, e
		}
	}

	user, err := findUser(ctx, s.pool, username)
	if err != nil {
		return LoginUser{}, err
	}
	hash := s.dummyHash()
	if user != nil {
		hash = []byte(user.PasswordHash)
	}
	valid := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	if user == nil || !valid || !user.IsActive {
		switch {
		case user == nil:
			fail(nil, reasonUnknownUser)
		case !valid:
			fail(&user.ID, reasonWrongPassword)
		default:
			fail(&user.ID, reasonInactive)
		}
		return LoginUser{}, apperr.New(apperr.CodeInvalidCredentials,
			i18n.Tr(ctx, "Username atau password salah. Cek lagi lalu coba masuk."), nil)
	}
	s.clearRateLimit(ctx, ipKey)
	s.clearRateLimit(ctx, userKey)
	b, err := jsjson.Marshal(auditMeta{IP: ip, UA: ua})
	if err != nil {
		return LoginUser{}, err
	}
	if err := insertAudit(context.WithoutCancel(ctx), s.pool, &user.ID, actionLogin, b); err != nil {
		return LoginUser{}, err
	}
	return LoginUser{ID: user.ID, FullName: user.FullName, Role: user.Role}, nil
}

// RecordLogout is old recordLogout: the logout row, an audit failure only logged.
func (s *Service) RecordLogout(ctx context.Context, userID, ip, ua string) {
	s.auditSafe(ctx, &userID, actionLogout, auditMeta{IP: ip, UA: jsstr.Slice(ua, uaMax)})
}

// checkRateLimit is old checkRateLimit: INCR, EXPIRE on the first hit, 429 past max. Redis failing or not answering
// skips the check with a warning (the login must still work).
func (s *Service) checkRateLimit(ctx context.Context, key string, maxHits int64) *apperr.Error {
	rdb := s.rdb
	n, err := redisx.Race(ctx, rateLimitTimeout, func(ctx context.Context) (int64, error) {
		// One MULTI with EXPIRE NX instead of the old INCR then EXPIRE on n == 1: the TTL is still set only on the
		// first hit, but a reply that arrives after the race gave up cannot leave a key without TTL (a permanent
		// lockout), and a key that lost its TTL heals on the next attempt. WithoutCancel: the race deadline must not
		// stop the pipeline halfway.
		var incr *redis.IntCmd
		wctx := context.WithoutCancel(ctx)
		_, err := rdb.TxPipelined(wctx, func(p redis.Pipeliner) error {
			incr = p.Incr(wctx, key)
			p.ExpireNX(wctx, key, rateWindow)
			return nil
		})
		if err != nil {
			return 0, err
		}
		return incr.Val(), nil
	})
	if err != nil {
		slog.WarnContext(ctx, "rate limit login dilewati: redis tidak tersedia", "err", err)
		return nil
	}
	if n > maxHits {
		return apperr.New(apperr.CodeTooManyAttempts, i18n.Tr(ctx, "Terlalu banyak percobaan masuk. Tunggu 5 menit lalu coba lagi."), nil)
	}
	return nil
}

// clearRateLimit is old clearRateLimit: DEL, failures ignored (not critical).
func (s *Service) clearRateLimit(ctx context.Context, key string) {
	rdb := s.rdb
	_, _ = redisx.Race(ctx, rateLimitTimeout, func(ctx context.Context) (int64, error) { return rdb.Del(ctx, key).Result() })
}

// auditSafe is old auditSafe: the activity log must not fail the request, a failed insert is only logged.
func (s *Service) auditSafe(ctx context.Context, actor *string, action string, data any) {
	b, err := jsjson.Marshal(data)
	if err == nil {
		err = insertAudit(context.WithoutCancel(ctx), s.pool, actor, action, b)
	}
	if err != nil {
		slog.WarnContext(ctx, "gagal mencatat log aktivitas", "err", err, "action", action)
	}
}
