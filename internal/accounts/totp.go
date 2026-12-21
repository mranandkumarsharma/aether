package accounts

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Two-step sign-in: after the password, a six-digit code from an
// authenticator app (TOTP, RFC 6238: SHA-1, 30-second steps), or one of ten
// recovery codes, each good once.

const (
	totpStep      = 30 * time.Second
	totpDigits    = 6
	recoveryCodes = 10
	// Issuer is the name an authenticator app shows for the account.
	Issuer = "Aether"
)

var (
	// ErrCodeNeeded says that the password was right and a code is needed too.
	ErrCodeNeeded = errors.New("a code from your authenticator app is needed")
	// ErrBadCode refuses a code that is wrong, used already, or out of time.
	ErrBadCode = errors.New("wrong code")
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// Setup is what an authenticator app is given: the secret to type in, and the
// otpauth address a QR code would hold.
type Setup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
}

// BeginTwoStep makes a new secret for an account, kept aside until a code
// from it confirms that the app has it. Two-step sign-in stays as it was.
func (s *Store) BeginTwoStep(ctx context.Context, name string) (Setup, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return Setup{}, err
	}
	secret := b32.EncodeToString(raw)
	if err := s.update(ctx, `UPDATE users SET totp_pending = ? WHERE name = ?`, secret, name); err != nil {
		return Setup{}, err
	}
	label := url.PathEscape(Issuer + ":" + name)
	q := url.Values{"secret": {secret}, "issuer": {Issuer}, "digits": {"6"}, "period": {"30"}, "algorithm": {"SHA1"}}
	return Setup{Secret: secret, URI: "otpauth://totp/" + label + "?" + q.Encode()}, nil
}

// EnableTwoStep turns two-step sign-in on with the secret BeginTwoStep made,
// once code shows the app has it. It returns new recovery codes, which are
// shown once and kept only as hashes.
func (s *Store) EnableTwoStep(ctx context.Context, name, code string) ([]string, error) {
	var pending string
	if err := s.db.QueryRowContext(ctx, `SELECT totp_pending FROM users WHERE name = ?`, name).Scan(&pending); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("read account: %w", err)
	}
	if pending == "" {
		return nil, fmt.Errorf("%w: start setting up two-step sign-in first", ErrInvalid)
	}
	step, ok := matchTOTP(pending, code, s.now(), 0)
	if !ok {
		return nil, ErrBadCode
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := s.update(ctx, `UPDATE users SET totp_secret = totp_pending, totp_pending = '', totp_last = ?, recovery = ? WHERE name = ?`,
		step, hashes, name); err != nil {
		return nil, err
	}
	return codes, nil
}

// DisableTwoStep turns two-step sign-in off, for its owner or an admin who
// helps someone who lost their phone and codes.
func (s *Store) DisableTwoStep(ctx context.Context, name string) error {
	return s.update(ctx, `UPDATE users SET totp_secret = '', totp_pending = '', totp_last = 0, recovery = '[]' WHERE name = ?`, name)
}

// VerifyWithCode is Verify, then, for an account with two-step sign-in, the
// code: from the app, or a recovery code, which is then used up. With no
// code it is ErrCodeNeeded, said only once the password was right.
func (s *Store) VerifyWithCode(ctx context.Context, name, password, code string) (User, error) {
	u, err := s.Verify(ctx, name, password)
	if err != nil || !u.TwoStep {
		return u, err
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return User{}, ErrCodeNeeded
	}
	ok, err := s.useCode(ctx, name, code)
	if err != nil {
		return User{}, err
	}
	if !ok {
		return User{}, ErrBadCode
	}
	return u, nil
}

// useCode checks a code and records its use, in one transaction, so that a
// code is never taken twice.
func (s *Store) useCode(ctx context.Context, name, code string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var secret, recovery string
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT totp_secret, totp_last, recovery FROM users WHERE name = ?`, name).
		Scan(&secret, &last, &recovery); err != nil {
		return false, fmt.Errorf("read account: %w", err)
	}
	if step, ok := matchTOTP(secret, code, s.now(), last); ok {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET totp_last = ? WHERE name = ?`, step, name); err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	var hashes []string
	if err := json.Unmarshal([]byte(recovery), &hashes); err != nil {
		return false, fmt.Errorf("read recovery codes: %w", err)
	}
	want := hashCode(code)
	for i, h := range hashes {
		if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			left, _ := json.Marshal(append(hashes[:i:i], hashes[i+1:]...))
			if _, err := tx.ExecContext(ctx, `UPDATE users SET recovery = ? WHERE name = ?`, string(left), name); err != nil {
				return false, err
			}
			return true, tx.Commit()
		}
	}
	return false, nil
}

// RecoveryLeft says how many recovery codes an account has not used.
func (s *Store) RecoveryLeft(ctx context.Context, name string) (int, error) {
	var recovery string
	if err := s.db.QueryRowContext(ctx, `SELECT recovery FROM users WHERE name = ?`, name).Scan(&recovery); err != nil {
		return 0, fmt.Errorf("read account: %w", err)
	}
	var hashes []string
	err := json.Unmarshal([]byte(recovery), &hashes)
	return len(hashes), err
}

// matchTOTP checks a code against the steps around now, one either side for
// clocks that differ, and only steps after last, so that no code is taken
// twice. It returns the step it matched.
func matchTOTP(secret, code string, now time.Time, last int64) (int64, bool) {
	key, err := b32.DecodeString(secret)
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if err != nil || len(code) != totpDigits {
		return 0, false
	}
	current := now.Unix() / int64(totpStep/time.Second)
	for _, step := range []int64{current - 1, current, current + 1} {
		if step > last && subtle.ConstantTimeCompare([]byte(totp(key, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// totp is the code for one step (RFC 4226 truncation).
func totp(key []byte, step int64) string {
	mac := hmac.New(sha1.New, key)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, n%1_000_000)
}

// newRecoveryCodes makes codes such as 4f9k-2m7q-xc8d, and their hashes.
func newRecoveryCodes() ([]string, string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	codes := make([]string, recoveryCodes)
	hashes := make([]string, recoveryCodes)
	for i := range codes {
		raw := make([]byte, 12)
		if _, err := rand.Read(raw); err != nil {
			return nil, "", err
		}
		var b strings.Builder
		for j, c := range raw {
			if j > 0 && j%4 == 0 {
				b.WriteByte('-')
			}
			b.WriteByte(alphabet[int(c)%len(alphabet)])
		}
		codes[i], hashes[i] = b.String(), hashCode(b.String())
	}
	out, err := json.Marshal(hashes)
	return codes, string(out), err
}

// hashCode is how a recovery code is kept. The codes are random and long,
// so a plain hash is enough; capitals and dashes do not count.
func hashCode(code string) string {
	clean := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	sum := sha256.Sum256([]byte(clean))
	return hex.EncodeToString(sum[:])
}
