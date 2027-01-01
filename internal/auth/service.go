package auth

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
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
	// bcryptCost is the cost of every new hash, also of the one compared when the account does not exist, so that answer
	// takes as long as for a real account.
	bcryptCost = 10
	uaMax      = 300 // ua.slice(0, 300)
	userMax    = 64  // username.slice(0, 64) in the failure row
)

// Audit actions and failure reasons (LoginFailReason).
const (
	actionLogin       = "login"
	actionLoginFailed = "login_failed"
	actionLogout      = "logout"

	reasonUnknownUser   = "unknown_user"
	reasonWrongPassword = "wrong_password"
	reasonInactive      = "inactive"
	reasonQuickLoginOff = "quick_login_off"
	reasonRateLimited   = "rate_limited"

	actionPasswordChange = "user_password_change"
	entityAccount        = "app_user"
)

// LoginAccount is what a successful login returns; Stamp goes into the session.
type LoginAccount struct {
	ID, FullName, Stamp string
}

// Service is the control room login (old auth.service): one for all sites, its audit rows are in schema core without a
// site. Safe for concurrent use.
type Service struct {
	core      *Core
	rdb       redis.Cmdable
	dummyHash func() []byte
}

// NewService builds the login service; rdb is Redis number 0, so attempts count for all sites together. The dummy hash is
// made on first use, like getDummyHash.
func NewService(core *Core, rdb redis.Cmdable) *Service {
	return &Service{core: core, rdb: rdb, dummyHash: sync.OnceValue(func() []byte {
		h, _ := bcrypt.GenerateFromPassword([]byte("tidak-dipakai"), bcryptCost) // fails only over 72 bytes
		return h
	})}
}

// client data of an audit row (`meta`); failData adds username and reason. The column is jsonb, so the key order is not
// kept anyway.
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

// attempt is one guess at the password of an account, at the login or at a password change (startAttempt).
type attempt struct {
	svc            *Service
	username       string
	meta           auditMeta
	userKey, ipKey string
}

func (s *Service) startAttempt(ctx context.Context, username, ip, ua string) (*attempt, error) {
	a := &attempt{
		svc: s, username: username, meta: auditMeta{IP: ip, UA: jsstr.Slice(ua, uaMax)},
		userKey: realtime.KeyLoginRateLimit(username), ipKey: realtime.KeyLoginRateLimitIP(username, ip),
	}
	for _, rl := range []struct {
		key string
		max int64
	}{{a.userKey, maxPerUser}, {a.ipKey, maxPerIP}} {
		if e := s.checkRateLimit(ctx, rl.key, rl.max); e != nil {
			a.fail(ctx, "", reasonRateLimited)
			return nil, e
		}
	}
	return a, nil
}

// fail records a failed attempt. actor is only set when the username exists; the typed one goes into the data.
func (a *attempt) fail(ctx context.Context, actor, reason string) {
	a.svc.auditSafe(ctx, actor, actionLoginFailed, failData{
		IP: a.meta.IP, UA: a.meta.UA, Username: jsstr.Slice(a.username, userMax), Reason: reason,
	})
}

func (a *attempt) clear(ctx context.Context) {
	a.svc.clearRateLimit(ctx, a.ipKey)
	a.svc.clearRateLimit(ctx, a.userKey)
}

// Login is old login: rate limit (per user first, then per user and IP), then the password and the state of the account.
// Which sites it may open is not looked at here. Every failure writes a login_failed row (an audit failure there is only
// logged) and gets the same answer; the success row is not optional, like the old await.
func (s *Service) Login(ctx context.Context, username, password, ip, ua string) (LoginAccount, error) {
	username = strings.ToLower(username) // shortcut: Go and JS lower-case a few letters (İ) differently, usernames are ASCII
	att, err := s.startAttempt(ctx, username, ip, ua)
	if err != nil {
		return LoginAccount{}, err
	}
	acc, err := findAccount(ctx, s.core.pool, username)
	if err != nil {
		return LoginAccount{}, err
	}
	hash, actor := s.dummyHash(), ""
	if acc != nil {
		hash, actor = []byte(acc.PasswordHash), acc.ID
	}
	valid := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	refused := ""
	switch {
	case acc == nil:
		refused = reasonUnknownUser
	case !valid:
		refused = reasonWrongPassword
	case !acc.IsActive:
		refused = reasonInactive
	case acc.IsDemo && !acc.QuickLogin:
		refused = reasonQuickLoginOff
	}
	if refused != "" {
		att.fail(ctx, actor, refused)
		return LoginAccount{}, apperr.New(apperr.CodeInvalidCredentials,
			i18n.Tr(ctx, "Username atau password salah. Cek lagi lalu coba masuk."), nil)
	}
	att.clear(ctx)
	if err := s.audit(ctx, s.core.pool, acc.ID, actionLogin, att.meta); err != nil {
		return LoginAccount{}, err
	}
	return LoginAccount{ID: acc.ID, FullName: acc.FullName, Stamp: PasswordStamp(acc.PasswordHash)}, nil
}

// ChangePassword replaces a temporary password, only while the account must change it. The temporary one is asked again,
// so a stolen session cannot set a password. It returns the stamp for the new session; every other session ends with the
// old password.
func (s *Service) ChangePassword(ctx context.Context, id, current, next, ip, ua string) (string, error) {
	acc, err := findAccount(ctx, s.core.pool, id)
	switch {
	case err != nil:
		return "", err
	case acc == nil || !acc.IsActive:
		return "", apperr.Unauthorized(ctx)
	case !acc.MustChangePassword:
		return "", apperr.Conflict(i18n.Tr(ctx, "Password akun ini sudah diganti. Buka halaman utama untuk lanjut."))
	}
	if problem := access.PasswordProblem(next); problem != "" {
		return "", apperr.BadRequest(i18n.Tr(ctx, "Password baru {0}.", i18n.Tr(ctx, problem)))
	}
	if next == current {
		return "", apperr.BadRequest(i18n.Tr(ctx, "Password baru harus beda dari password sementara."))
	}
	att, err := s.startAttempt(ctx, id, ip, ua)
	if err != nil {
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(acc.PasswordHash), []byte(current)) != nil {
		att.fail(ctx, id, reasonWrongPassword)
		return "", apperr.New(apperr.CodeInvalidCredentials,
			i18n.Tr(ctx, "Password sementara salah. Cek lagi, atau minta admin mereset password."), nil)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), bcryptCost)
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, s.core.pool, func(tx pgx.Tx) error {
		ok, err := replacePassword(ctx, tx, id, acc.PasswordHash, string(hash))
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Conflict(i18n.Tr(ctx, "Password akun ini baru saja direset. Keluar, lalu masuk dengan password sementara yang baru."))
		}
		// without IP and device: this row is not deleted after 90 days like the login rows
		return s.audit(ctx, tx, id, actionPasswordChange, struct{}{})
	})
	if err != nil {
		return "", err
	}
	att.clear(ctx)
	return PasswordStamp(string(hash)), nil
}

// RecordLogout is old recordLogout: the logout row, an audit failure only logged.
func (s *Service) RecordLogout(ctx context.Context, userID, ip, ua string) {
	s.auditSafe(ctx, userID, actionLogout, auditMeta{IP: ip, UA: jsstr.Slice(ua, uaMax)})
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
func (s *Service) auditSafe(ctx context.Context, actor, action string, data any) {
	if err := s.audit(ctx, s.core.pool, actor, action, data); err != nil {
		slog.WarnContext(ctx, "gagal mencatat log aktivitas", "err", err, "action", action)
	}
}
