package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/ocnaibill/portalframe/internal/auth"
	"github.com/ocnaibill/portalframe/internal/config"
)

const usersUsage = `Uso: portalframe users [-config arquivo] <comando> [usuário]

Gerencia as contas do painel direto no arquivo (útil para recuperar o acesso).
O portalframe em execução percebe as mudanças sozinho.

Comandos:
  list               lista os usuários
  add <usuário>      cria um usuário (pede a senha)
  passwd <usuário>   troca a senha (pede a senha nova)
  reset-2fa <usuário> desliga o 2FA de quem perdeu o celular
  remove <usuário>   remove o usuário

No Docker: docker exec -it portalframe /portalframe users list
`

func usersCommand(args []string) int {
	fs := flag.NewFlagSet("users", flag.ContinueOnError)
	configPath := fs.String("config", envOr("PORTALFRAME_CONFIG", "config.yaml"), "arquivo de configuração")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usersUsage) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "erro na configuração %s:\n%v\n", *configPath, err)
		return 1
	}
	users, err := auth.OpenUsers(usersPath(*configPath, cfg))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	cmd, name := fs.Arg(0), ""
	if fs.NArg() > 1 {
		name = auth.NormalizeUsername(fs.Arg(1))
	}
	needName := map[string]bool{"add": true, "passwd": true, "reset-2fa": true, "remove": true}
	if needName[cmd] && name == "" {
		fmt.Fprintf(os.Stderr, "informe o usuário: portalframe users %s <usuário>\n", cmd)
		return 2
	}

	switch cmd {
	case "list":
		list := users.List()
		if len(list) == 0 {
			fmt.Println("nenhum usuário. Crie um com: portalframe users add <usuário>")
			return 0
		}
		for _, u := range list {
			twofa := "sem 2FA"
			if u.HasTOTP() {
				twofa = "2FA ligado"
			}
			last := "nunca entrou"
			if !u.LastLogin.IsZero() {
				last = "último login " + u.LastLogin.Local().Format("02/01/2006 15:04")
			}
			fmt.Printf("%-20s %-11s %s\n", u.Username, twofa, last)
		}
	case "add":
		pw, err := readNewPassword()
		if err == nil {
			err = users.Create(name, pw)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Printf("usuário %s criado\n", name)
	case "passwd":
		if _, ok := users.Get(name); !ok {
			return fail(auth.ErrUserNotFound)
		}
		pw, err := readNewPassword()
		if err == nil {
			err = users.SetPassword(name, pw)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Printf("senha de %s trocada (sessões abertas no painel continuam até expirar ou sair)\n", name)
	case "reset-2fa":
		if err := users.SetTOTP(name, ""); err != nil {
			return fail(err)
		}
		fmt.Printf("2FA de %s desligado; ligue de novo pelo painel\n", name)
	case "remove":
		if err := users.Delete(name); err != nil {
			return fail(err)
		}
		fmt.Printf("usuário %s removido\n", name)
	default:
		fs.Usage()
		return 2
	}
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "erro:", err)
	return 1
}

// readNewPassword pede a senha duas vezes sem mostrar na tela. Se a entrada
// não for um terminal (ex.: echo ... | portalframe users add), lê uma linha.
func readNewPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("não consegui ler a senha da entrada")
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprintf(os.Stderr, "Senha (mínimo %d caracteres): ", auth.MinPasswordLen)
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repita a senha: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		time.Sleep(200 * time.Millisecond)
		return "", errors.New("as senhas não conferem")
	}
	return string(a), nil
}
