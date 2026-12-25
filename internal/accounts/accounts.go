// Package accounts holds the people who may sign in to Aether's page: their
// names, roles, and password hashes, in a database of their own.
//
// The owner is the person whose Mac this is. The account always exists, is
// always an admin, and holds the data Aether had before there were accounts.
// It signs in from this Mac with `aether ui`, and with a password once one is set.
package accounts

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite" // The database driver.
)

// Owner names the account of the person whose Mac this is.
const Owner = "owner"

// Role says what an account may do. An admin manages accounts and what each
// may reach; a member works only with its own agents and workflows.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

var (
	ErrNotFound = errors.New("no such account")
	ErrExists   = errors.New("an account of that name already exists")
	ErrInvalid  = errors.New("invalid account")
	// ErrBadLogin is the one answer to a wrong name, a wrong password, a
	// disabled account, or one with no password, so as not to say which.
	ErrBadLogin = errors.New("wrong name or password")
)

const (
	minPassword = 12
	maxPassword = 256
	// iterations of PBKDF2-HMAC-SHA256, as OWASP advises for it.
	iterations = 600_000
)

var validName = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

// User is one account, without its password.
type User struct {
	Name        string `json:"name"`
	Role        Role   `json:"role"`
	Disabled    bool   `json:"disabled"`
	HasPassword bool   `json:"has_password"`
	// TwoStep says that signing in with the password also needs a code.
	TwoStep   bool      `json:"two_step"`
	CreatedAt time.Time `json:"created_at"`
	Grants    Grants    `json:"grants"`
}

// Admin says whether the account manages others.
func (u User) Admin() bool { return u.Role == RoleAdmin }

// Store keeps the accounts.
type Store struct {
	db         *sql.DB
	iterations int
	now        func() time.Time
	// dummy is a hash checked when a name is unknown, so that a wrong name
	// takes as long to refuse as a wrong password.
	dummy string
}

// Open opens, or creates, the accounts database, with the owner's account in it.
func Open(ctx context.Context, path string) (*Store, error) {
	return open(ctx, path, iterations)
}

func open(ctx context.Context, path string, iter int) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open accounts: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, iterations: iter, now: time.Now}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS users (
		name       TEXT PRIMARY KEY,
		role       TEXT NOT NULL,
		password   TEXT NOT NULL DEFAULT '',
		disabled   INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		grants     TEXT NOT NULL DEFAULT '{}'
	)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("create accounts: %w", err)
	}
	// Accounts made before grants, or two-step sign-in, existed gain them.
	for _, c := range [][2]string{{"grants", `TEXT NOT NULL DEFAULT '{}'`}, {"totp_secret", `TEXT NOT NULL DEFAULT ''`},
		{"totp_pending", `TEXT NOT NULL DEFAULT ''`}, {"totp_last", `INTEGER NOT NULL DEFAULT 0`}, {"recovery", `TEXT NOT NULL DEFAULT '[]'`}} {
		if err := addColumn(ctx, db, c[0], c[1]); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO users (name, role, created_at) VALUES (?, ?, ?)`,
		Owner, RoleAdmin, s.now().UnixNano()); err != nil {
		db.Close()
		return nil, fmt.Errorf("create the owner's account: %w", err)
	}
	if s.dummy, err = hash("not a password of anyone's", iter); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// addColumn adds a column to users, unless it is there.
func addColumn(ctx context.Context, db *sql.DB, name, kind string) error {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('users')`)
	if err != nil {
		return fmt.Errorf("read accounts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var have string
		if err := rows.Scan(&have); err != nil {
			return err
		}
		if have == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if _, err := db.ExecContext(ctx, `ALTER TABLE users ADD COLUMN `+name+` `+kind); err != nil {
		return fmt.Errorf("add %s to accounts: %w", name, err)
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// CheckName says whether a name may be an account's.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("%w: a name is 2 to 32 lower-case letters, digits, - or _, starting with a letter", ErrInvalid)
	}
	return nil
}

// CheckPassword says whether a password is long enough, and not too long.
func CheckPassword(password string) error {
	if n := utf8.RuneCountInString(password); n < minPassword || len(password) > maxPassword {
		return fmt.Errorf("%w: a password is at least %d characters", ErrInvalid, minPassword)
	}
	return nil
}

func checkRole(r Role) error {
	if r != RoleAdmin && r != RoleMember {
		return fmt.Errorf("%w: role must be admin or member", ErrInvalid)
	}
	return nil
}

// Change is a change to an account; what is nil stays.
type Change struct {
	Role     *Role
	Disabled *bool
	Password *string
}

// CheckChange says whether all of a change may be made, so that one part is
// not made when another is refused.
func CheckChange(name string, c Change) error {
	var errs []error
	if c.Role != nil {
		errs = append(errs, checkRole(*c.Role), checkOwnerRole(name, *c.Role))
	}
	if c.Disabled != nil {
		errs = append(errs, checkOwnerDisabled(name, *c.Disabled))
	}
	if c.Password != nil {
		errs = append(errs, CheckPassword(*c.Password))
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func checkOwnerRole(name string, role Role) error {
	if name == Owner && role != RoleAdmin {
		return fmt.Errorf("%w: the owner is always an admin", ErrInvalid)
	}
	return nil
}

func checkOwnerDisabled(name string, disabled bool) error {
	if name == Owner && disabled {
		return fmt.Errorf("%w: the owner cannot be disabled", ErrInvalid)
	}
	return nil
}

// List returns every account, the owner first, then by name.
func (s *Store) List(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, role, password != '', disabled, created_at, grants, totp_secret != '' FROM users
		ORDER BY name != ?, name`, Owner)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

type row interface{ Scan(...any) error }

func scan(r row) (User, error) {
	var u User
	var created int64
	var grants string
	if err := r.Scan(&u.Name, &u.Role, &u.HasPassword, &u.Disabled, &created, &grants, &u.TwoStep); err != nil {
		return u, err
	}
	u.CreatedAt = time.Unix(0, created).UTC()
	if err := json.Unmarshal([]byte(grants), &u.Grants); err != nil {
		return u, fmt.Errorf("read grants: %w", err)
	}
	return u, nil
}

// Get returns one account.
func (s *Store) Get(ctx context.Context, name string) (User, error) {
	u, err := scan(s.db.QueryRowContext(ctx, `SELECT name, role, password != '', disabled, created_at, grants, totp_secret != '' FROM users WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	if err != nil {
		return u, fmt.Errorf("read account: %w", err)
	}
	return u, nil
}

// Add makes an account with a password.
func (s *Store) Add(ctx context.Context, name, password string, role Role) (User, error) {
	if err := errors.Join(CheckName(name), CheckPassword(password), checkRole(role)); err != nil {
		return User{}, err
	}
	h, err := hash(password, s.iterations)
	if err != nil {
		return User{}, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO users (name, role, password, created_at) VALUES (?, ?, ?, ?)`,
		name, role, h, s.now().UnixNano())
	if err != nil {
		return User{}, fmt.Errorf("add account: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return User{}, ErrExists
	}
	return s.Get(ctx, name)
}

// SetPassword replaces an account's password.
func (s *Store) SetPassword(ctx context.Context, name, password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	h, err := hash(password, s.iterations)
	if err != nil {
		return err
	}
	return s.update(ctx, `UPDATE users SET password = ? WHERE name = ?`, h, name)
}

// SetRole makes an account an admin or a member. The owner stays an admin.
func (s *Store) SetRole(ctx context.Context, name string, role Role) error {
	if err := checkRole(role); err != nil {
		return err
	}
	if err := checkOwnerRole(name, role); err != nil {
		return err
	}
	return s.update(ctx, `UPDATE users SET role = ? WHERE name = ?`, role, name)
}

// SetDisabled stops an account signing in, or lets it again. The owner cannot be disabled.
func (s *Store) SetDisabled(ctx context.Context, name string, disabled bool) error {
	if err := checkOwnerDisabled(name, disabled); err != nil {
		return err
	}
	return s.update(ctx, `UPDATE users SET disabled = ? WHERE name = ?`, disabled, name)
}

// Remove deletes an account. The owner cannot be removed.
func (s *Store) Remove(ctx context.Context, name string) error {
	if name == Owner {
		return fmt.Errorf("%w: the owner cannot be removed", ErrInvalid)
	}
	return s.update(ctx, `DELETE FROM users WHERE name = ?`, name)
}

func (s *Store) update(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("change account: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Verify checks a name and password, and returns the account. Every refusal
// is ErrBadLogin, and takes about as long.
func (s *Store) Verify(ctx context.Context, name, password string) (User, error) {
	var u User
	var stored string
	var created int64
	var grants string
	err := s.db.QueryRowContext(ctx, `SELECT name, role, password, disabled, created_at, grants, totp_secret != '' FROM users WHERE name = ?`, name).
		Scan(&u.Name, &u.Role, &stored, &u.Disabled, &created, &grants, &u.TwoStep)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && stored == "") {
		matches(s.dummy, password)
		return User{}, ErrBadLogin
	}
	if err != nil {
		return User{}, fmt.Errorf("read account: %w", err)
	}
	if !matches(stored, password) || u.Disabled {
		return User{}, ErrBadLogin
	}
	u.HasPassword, u.CreatedAt = true, time.Unix(0, created).UTC()
	if err := json.Unmarshal([]byte(grants), &u.Grants); err != nil {
		return User{}, fmt.Errorf("read grants: %w", err)
	}
	return u, nil
}

// hash derives a key from a password with a new random salt, written as
// pbkdf2-sha256$iterations$salt$key.
func hash(password string, iter int) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return "pbkdf2-sha256$" + strconv.Itoa(iter) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

// matches says whether a password gives the stored hash, comparing in
// constant time.
func matches(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}
