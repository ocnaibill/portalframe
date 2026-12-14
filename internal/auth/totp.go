package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"
)

// TOTP (RFC 6238) no formato que todo app autenticador entende:
// SHA-1, 6 dígitos, janelas de 30 segundos.
const (
	totpPeriod = 30
	totpDigits = 6
	totpSkew   = 1 // aceita uma janela antes e uma depois (relógio adiantado/atrasado)
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret gera um segredo de 160 bits em base32.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

func totpAt(secret string, counter uint64) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, counter)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, code%1_000_000), nil
}

// TOTPCode devolve o código válido no instante t (usado em testes e no CLI).
func TOTPCode(secret string, t time.Time) (string, error) {
	return totpAt(secret, uint64(t.Unix()/totpPeriod))
}

// verifyTOTP devolve a janela (counter) em que o código bate, se bater.
func verifyTOTP(secret, code string, t time.Time) (uint64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits {
		return 0, false
	}
	now := uint64(t.Unix() / totpPeriod)
	for d := -totpSkew; d <= totpSkew; d++ {
		c := uint64(int64(now) + int64(d))
		want, err := totpAt(secret, c)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return c, true
		}
	}
	return 0, false
}

// TOTPGuard verifica códigos e impede que o mesmo código seja usado duas
// vezes (alguém que viu o código por cima do ombro não consegue reutilizar).
type TOTPGuard struct {
	mu   sync.Mutex
	used map[string]uint64 // usuário -> última janela usada
	now  func() time.Time
}

func NewTOTPGuard() *TOTPGuard { return &TOTPGuard{used: map[string]uint64{}, now: time.Now} }

// Verify confere o código do usuário e marca a janela como usada.
func (g *TOTPGuard) Verify(username, secret, code string) bool {
	c, ok := verifyTOTP(secret, code, g.now())
	if !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if last, seen := g.used[username]; seen && c <= last {
		return false
	}
	g.used[username] = c
	return true
}

// TOTPURI monta o link otpauth:// que os apps autenticadores leem do QR code.
func TOTPURI(issuer, username, secret string) string {
	label := url.PathEscape(issuer + ":" + username)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(totpDigits))
	q.Set("period", fmt.Sprint(totpPeriod))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// QRCodeSVG desenha o texto como QR code em SVG (sem depender de serviço externo).
func QRCodeSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	size := code.Size + 2*quiet
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, size, size)
	fmt.Fprintf(&sb, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, size, size)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&sb, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String(), nil
}
