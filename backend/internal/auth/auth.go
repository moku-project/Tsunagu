package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tsunagu/backend/internal/db/sqlcgen"
)

const (
	keyPasswordHash  = "auth_password_hash"
	keySessionSecret = "auth_session_secret"
	sessionTTL       = 30 * 24 * time.Hour
)

var ErrWrongPassword = errors.New("incorrect password")
var ErrNoPasswordSet = errors.New("no password set")

type Manager struct {
	q *sqlcgen.Queries

	mu     sync.RWMutex
	hash   string
	secret []byte
	loaded bool

	limiter loginLimiter
}

func New(q *sqlcgen.Queries) *Manager {
	return &Manager{q: q}
}

func (m *Manager) ensureLoaded(ctx context.Context) error {
	m.mu.RLock()
	if m.loaded {
		m.mu.RUnlock()
		return nil
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loaded {
		return nil
	}

	hash, err := m.q.GetSetting(ctx, keyPasswordHash)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	secretStr, err := m.q.GetSetting(ctx, keySessionSecret)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if secretStr == "" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		secretStr = base64.RawURLEncoding.EncodeToString(raw)
		if err := m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keySessionSecret, Value: secretStr}); err != nil {
			return err
		}
	}
	secret, err := base64.RawURLEncoding.DecodeString(secretStr)
	if err != nil {
		return fmt.Errorf("decode session secret: %w", err)
	}

	m.hash = hash
	m.secret = secret
	m.loaded = true
	return nil
}

func (m *Manager) PasswordSet(ctx context.Context) bool {
	if err := m.ensureLoaded(ctx); err != nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hash != ""
}

func (m *Manager) SetPassword(ctx context.Context, newPassword string) error {
	if err := m.ensureLoaded(ctx); err != nil {
		return err
	}
	if newPassword == "" {
		return errors.New("password must not be empty")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keyPasswordHash, Value: string(hashed)}); err != nil {
		return err
	}
	m.hash = string(hashed)
	return m.rotateSecretLocked(ctx)
}

func (m *Manager) DisablePassword(ctx context.Context) error {
	if err := m.ensureLoaded(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keyPasswordHash, Value: ""}); err != nil {
		return err
	}
	m.hash = ""
	return m.rotateSecretLocked(ctx)
}

func (m *Manager) Login(ctx context.Context, password string) (string, time.Time, error) {
	return m.LoginFrom(ctx, "", password)
}

// LoginFrom is Login for a client at addr (its IP address). After a few wrong
// passwords from one address, further attempts from it are refused for a
// while, doubling each time, so a password can't be guessed at full speed.
func (m *Manager) LoginFrom(ctx context.Context, addr, password string) (string, time.Time, error) {
	if err := m.ensureLoaded(ctx); err != nil {
		return "", time.Time{}, err
	}
	if wait := m.limiter.blocked(addr, time.Now()); wait > 0 {
		return "", time.Time{}, &TooManyAttemptsError{RetryAfter: wait}
	}
	m.mu.RLock()
	hash, secret := m.hash, m.secret
	m.mu.RUnlock()

	if hash == "" {
		return "", time.Time{}, ErrNoPasswordSet
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		m.limiter.failed(addr, time.Now())
		return "", time.Time{}, ErrWrongPassword
	}
	m.limiter.succeeded(addr)
	exp := time.Now().Add(sessionTTL)
	return issueToken(secret, exp), exp, nil
}

// VerifySession reports whether token is a currently-valid, unexpired session
// token. It never checks the static api_token — that check is separate.
func (m *Manager) VerifySession(ctx context.Context, token string) bool {
	if err := m.ensureLoaded(ctx); err != nil {
		return false
	}
	m.mu.RLock()
	hash, secret := m.hash, m.secret
	m.mu.RUnlock()
	if hash == "" {
		return false
	}
	return verifyToken(secret, token)
}

func issueToken(secret []byte, exp time.Time) string {
	payload := strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func verifyToken(secret []byte, token string) bool {
	payload, sigStr, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(payload, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return hmac.Equal(mac.Sum(nil), got)
}

// rotateSecretLocked replaces the session secret, which signs out every
// session: setting, changing or removing the password must not leave tokens
// issued under the old one working. m.mu must be held.
func (m *Manager) rotateSecretLocked(ctx context.Context) error {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	if err := m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keySessionSecret, Value: base64.RawURLEncoding.EncodeToString(raw)}); err != nil {
		return err
	}
	m.secret = raw
	return nil
}

// TooManyAttemptsError is returned while an address is locked out.
type TooManyAttemptsError struct{ RetryAfter time.Duration }

func (e *TooManyAttemptsError) Error() string {
	return fmt.Sprintf("too many failed logins; try again in %s", e.RetryAfter.Round(time.Second))
}

const (
	freeAttempts  = 5
	maxLockout    = 15 * time.Minute
	forgetFailure = time.Hour
)

// loginLimiter counts failed logins per address.
type loginLimiter struct {
	mu    sync.Mutex
	addrs map[string]*failures
}

type failures struct {
	count int
	last  time.Time
	until time.Time
}

func (l *loginLimiter) blocked(addr string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f := l.addrs[addr]; f != nil && now.Before(f.until) {
		return f.until.Sub(now)
	}
	return 0
}

func (l *loginLimiter) failed(addr string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.addrs == nil {
		l.addrs = map[string]*failures{}
	}
	if len(l.addrs) > 4096 {
		for a, f := range l.addrs {
			if now.Sub(f.last) > forgetFailure {
				delete(l.addrs, a)
			}
		}
	}
	f := l.addrs[addr]
	if f == nil || now.Sub(f.last) > forgetFailure {
		f = &failures{}
		l.addrs[addr] = f
	}
	f.count++
	f.last = now
	if over := f.count - freeAttempts; over >= 0 {
		lock := time.Second << min(over, 10)
		f.until = now.Add(min(lock, maxLockout))
	}
}

func (l *loginLimiter) succeeded(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.addrs, addr)
}
