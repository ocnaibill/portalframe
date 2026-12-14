package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// ErrConflict indica que a configuração mudou desde que o painel a leu.
var ErrConflict = errors.New("a configuração mudou desde que você abriu o painel; recarregue antes de aplicar")

// Store guarda a configuração em uso, grava no disco e avisa quem precisa
// saber quando ela muda (o proxy, o nível de log...).
type Store struct {
	path      string
	mu        sync.Mutex
	cfg       *Config
	rev       uint64
	listeners []func(*Config)
}

// Open carrega a configuração de path.
func Open(path string) (*Store, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, cfg: cfg, rev: 1}, nil
}

// Path devolve o caminho do arquivo de configuração.
func (s *Store) Path() string { return s.path }

// Current devolve uma cópia da configuração em uso e sua revisão.
func (s *Store) Current() (*Config, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Clone(), s.rev
}

// OnChange registra uma função chamada (com uma cópia) sempre que a configuração muda.
func (s *Store) OnChange(fn func(*Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

// Reload relê o arquivo do disco (usado no SIGHUP). Se o arquivo estiver
// inválido, a configuração atual continua valendo.
func (s *Store) Reload() (*Config, error) {
	cfg, err := Load(s.path)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set(cfg)
	return cfg.Clone(), nil
}

// Update valida cfg, grava no disco e aplica. baseRev precisa ser a revisão
// lida em Current; se outra mudança aconteceu no meio, devolve ErrConflict.
// A seção admin não é alterada por aqui: vale a que já está em uso.
func (s *Store) Update(baseRev uint64, cfg *Config) (uint64, error) {
	cfg = cfg.Clone()
	cfg.Normalize()

	s.mu.Lock()
	defer s.mu.Unlock()
	if baseRev != s.rev {
		return s.rev, ErrConflict
	}
	cfg.Admin = s.cfg.Admin
	if err := cfg.Validate(); err != nil {
		return s.rev, err
	}
	b, err := cfg.Marshal()
	if err != nil {
		return s.rev, err
	}
	if err := writeFileAtomic(s.path, b); err != nil {
		return s.rev, fmt.Errorf("não consegui gravar %s: %w", s.path, err)
	}
	s.set(cfg)
	return s.rev, nil
}

func (s *Store) set(cfg *Config) {
	s.cfg = cfg
	s.rev++
	for _, fn := range s.listeners {
		fn(cfg.Clone())
	}
}

// writeFileAtomic grava num arquivo temporário e renomeia, para nunca deixar
// a configuração pela metade se algo der errado no meio.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".portalframe-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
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
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
