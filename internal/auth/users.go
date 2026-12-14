// Package auth cuida das contas do painel: usuários com senha (bcrypt),
// 2FA opcional (TOTP), sessões e proteção contra força bruta.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	bcryptCost     = 12
	MinPasswordLen = 10
	maxPasswordLen = 72 // limite do bcrypt, em bytes
)

var (
	ErrUserNotFound = errors.New("usuário não encontrado")
	ErrUserExists   = errors.New("já existe um usuário com esse nome")
	ErrLastUser     = errors.New("não dá para remover o último usuário")
	usernameRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)
)

// User é uma conta do painel, como fica gravada no arquivo.
type User struct {
	Username     string    `json:"username"`
	PasswordHash string    `json:"password_hash"`
	TOTPSecret   string    `json:"totp_secret,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastLogin    time.Time `json:"last_login,omitzero"`
}

// HasTOTP diz se o usuário tem 2FA ligado.
func (u *User) HasTOTP() bool { return u.TOTPSecret != "" }

// CheckPassword compara a senha com o hash em tempo constante.
func (u *User) CheckPassword(password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil
}

// dummyHash é usado para gastar o mesmo tempo quando o usuário não existe,
// para não dar pista de quais nomes de usuário são válidos.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("portalframe-dummy-password"), bcryptCost)

func burnPasswordCheck(password string) {
	bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
}

// NormalizeUsername deixa o nome no formato usado para comparar.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidateUsername confere o formato do nome de usuário.
func ValidateUsername(s string) error {
	if !usernameRe.MatchString(s) {
		return errors.New("o usuário precisa ter de 2 a 32 caracteres: letras minúsculas, números, ponto, hífen ou _")
	}
	return nil
}

// ValidatePassword aplica a política de senha.
func ValidatePassword(password, username string) error {
	switch {
	case utf8.RuneCountInString(password) < MinPasswordLen:
		return fmt.Errorf("a senha precisa ter pelo menos %d caracteres", MinPasswordLen)
	case len(password) > maxPasswordLen:
		return fmt.Errorf("a senha pode ter no máximo %d bytes", maxPasswordLen)
	case username != "" && strings.Contains(strings.ToLower(password), username):
		return errors.New("a senha não pode conter o nome de usuário")
	}
	return nil
}

func hashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(b), err
}

// Users guarda as contas num arquivo JSON (permissão 0600). Se o arquivo
// for mudado por fora (ex.: comando `portalframe users`), ele é relido.
type Users struct {
	path  string
	mu    sync.Mutex
	users map[string]*User
	mtime time.Time
}

type usersFile struct {
	Users []*User `json:"users"`
}

// OpenUsers abre (ou prepara para criar) o arquivo de usuários.
func OpenUsers(path string) (*Users, error) {
	u := &Users{path: path, users: map[string]*User{}}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.reloadLocked(true); err != nil {
		return nil, err
	}
	return u, nil
}

// Path devolve o caminho do arquivo de usuários.
func (u *Users) Path() string { return u.path }

func (u *Users) reloadLocked(force bool) error {
	st, err := os.Stat(u.path)
	if errors.Is(err, os.ErrNotExist) {
		u.users = map[string]*User{}
		u.mtime = time.Time{}
		return nil
	}
	if err != nil {
		return err
	}
	if !force && st.ModTime().Equal(u.mtime) {
		return nil
	}
	if st.Mode().Perm()&0o077 != 0 {
		os.Chmod(u.path, 0o600) // o arquivo tem hashes: só o dono lê
	}
	b, err := os.ReadFile(u.path)
	if err != nil {
		return err
	}
	var f usersFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("arquivo de usuários %s inválido: %w", u.path, err)
	}
	users := map[string]*User{}
	for _, usr := range f.Users {
		users[usr.Username] = usr
	}
	u.users = users
	u.mtime = st.ModTime()
	return nil
}

func (u *Users) saveLocked() error {
	list := make([]*User, 0, len(u.users))
	for _, usr := range u.users {
		list = append(list, usr)
	}
	slices.SortFunc(list, func(a, b *User) int { return strings.Compare(a.Username, b.Username) })
	b, err := json.MarshalIndent(usersFile{Users: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(u.path, append(b, '\n')); err != nil {
		return err
	}
	if st, err := os.Stat(u.path); err == nil {
		u.mtime = st.ModTime()
	}
	return nil
}

// refresh relê o arquivo se ele mudou por fora. Erros de leitura mantêm o
// que já está em memória.
func (u *Users) refreshLocked() { u.reloadLocked(false) }

// Count devolve quantos usuários existem.
func (u *Users) Count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	return len(u.users)
}

// Get devolve uma cópia do usuário.
func (u *Users) Get(username string) (User, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	usr, ok := u.users[NormalizeUsername(username)]
	if !ok {
		return User{}, false
	}
	return *usr, true
}

// List devolve cópias de todos os usuários, em ordem alfabética.
func (u *Users) List() []User {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	out := make([]User, 0, len(u.users))
	for _, usr := range u.users {
		out = append(out, *usr)
	}
	slices.SortFunc(out, func(a, b User) int { return strings.Compare(a.Username, b.Username) })
	return out
}

// Authenticate confere usuário e senha. Gasta o mesmo tempo quando o
// usuário não existe.
func (u *Users) Authenticate(username, password string) (User, bool) {
	usr, ok := u.Get(username)
	if !ok {
		burnPasswordCheck(password)
		return User{}, false
	}
	if !usr.CheckPassword(password) {
		return User{}, false
	}
	return usr, true
}

// Create cria um usuário novo.
func (u *Users) Create(username, password string) error {
	username = NormalizeUsername(username)
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if err := ValidatePassword(password, username); err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	if _, ok := u.users[username]; ok {
		return ErrUserExists
	}
	u.users[username] = &User{Username: username, PasswordHash: hash, CreatedAt: time.Now().UTC()}
	return u.saveLocked()
}

// SetPassword troca a senha do usuário.
func (u *Users) SetPassword(username, password string) error {
	username = NormalizeUsername(username)
	if err := ValidatePassword(password, username); err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	return u.update(username, func(usr *User) { usr.PasswordHash = hash })
}

// SetTOTP liga (secret != "") ou desliga (secret == "") o 2FA do usuário.
func (u *Users) SetTOTP(username, secret string) error {
	return u.update(NormalizeUsername(username), func(usr *User) { usr.TOTPSecret = secret })
}

// TouchLogin registra o horário do último login.
func (u *Users) TouchLogin(username string) error {
	return u.update(NormalizeUsername(username), func(usr *User) { usr.LastLogin = time.Now().UTC() })
}

// Delete remove o usuário. O último usuário não pode ser removido.
func (u *Users) Delete(username string) error {
	username = NormalizeUsername(username)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	if _, ok := u.users[username]; !ok {
		return ErrUserNotFound
	}
	if len(u.users) == 1 {
		return ErrLastUser
	}
	delete(u.users, username)
	return u.saveLocked()
}

func (u *Users) update(username string, fn func(*User)) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.refreshLocked()
	usr, ok := u.users[username]
	if !ok {
		return ErrUserNotFound
	}
	cp := *usr
	fn(&cp)
	u.users[username] = &cp
	if err := u.saveLocked(); err != nil {
		u.users[username] = usr
		return err
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".portalframe-users-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
