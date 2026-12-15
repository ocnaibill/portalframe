package panel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Carinhas de skin: o painel mostra a cabeça (8x8) da skin de cada jogador.
// Quem busca é o portalframe, não o navegador, então a CSP continua fechada
// e só sai da rede o nick do jogador (para a API da Mojang).
//
// Se a busca falhar (sem internet, nick que não existe, servidor pirata),
// devolve uma carinha gerada a partir do nick, sempre a mesma para o mesmo nome.

var (
	validNick = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)
	validUUID = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
)

const (
	skinTTL      = 6 * time.Hour
	skinFailTTL  = 30 * time.Minute
	skinTimeout  = 6 * time.Second
	skinMaxItems = 1024
	skinMaxBytes = 1 << 20
)

type skinEntry struct {
	png     []byte
	expires time.Time
}

type skinCache struct {
	profileURL  string // https://api.mojang.com/users/profiles/minecraft/
	sessionURL  string // https://sessionserver.mojang.com/session/minecraft/profile/
	textureHost string // só baixa a imagem deste host
	client      *http.Client
	log         *slog.Logger

	mu       sync.Mutex
	items    map[string]skinEntry
	inflight map[string]chan struct{}
	sem      chan struct{} // limita buscas simultâneas
}

func newSkinCache(log *slog.Logger) *skinCache {
	return &skinCache{
		log:         log,
		profileURL:  "https://api.mojang.com/users/profiles/minecraft/",
		sessionURL:  "https://sessionserver.mojang.com/session/minecraft/profile/",
		textureHost: "textures.minecraft.net",
		client: &http.Client{
			Timeout: skinTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		items:    map[string]skinEntry{},
		inflight: map[string]chan struct{}{},
		sem:      make(chan struct{}, 4),
	}
}

func (p *Panel) handleSkin(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var img []byte
	if validNick.MatchString(name) {
		img = p.skins.head(r.Context(), name)
	} else {
		img = generatedHead(name)
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	// A carinha gerada fica pouco tempo no navegador: quando a busca na
	// Mojang voltar a funcionar, a skin de verdade aparece logo.
	if bytes.Equal(img, generatedHead(name)) {
		h.Set("Cache-Control", "private, max-age=300")
	} else {
		h.Set("Cache-Control", "private, max-age=3600")
	}
	w.Write(img)
}

// head devolve o PNG 8x8 da cabeça, do cache ou buscando na Mojang.
func (c *skinCache) head(ctx context.Context, name string) []byte {
	key := strings.ToLower(name)
	for {
		c.mu.Lock()
		if e, ok := c.items[key]; ok && time.Now().Before(e.expires) {
			c.mu.Unlock()
			return e.png
		}
		wait, busy := c.inflight[key]
		if !busy {
			done := make(chan struct{})
			c.inflight[key] = done
			c.mu.Unlock()
			return c.fill(key, name, done)
		}
		c.mu.Unlock()
		select {
		case <-wait: // outra requisição buscou: tenta o cache de novo
		case <-ctx.Done():
			return generatedHead(name)
		}
	}
}

func (c *skinCache) fill(key, name string, done chan struct{}) []byte {
	defer func() {
		c.mu.Lock()
		delete(c.inflight, key)
		c.mu.Unlock()
		close(done)
	}()

	// Não usa o contexto da requisição: se o navegador desistir, a busca
	// termina mesmo assim e fica no cache para a próxima vez.
	ctx, cancel := context.WithTimeout(context.Background(), 2*skinTimeout)
	defer cancel()

	c.sem <- struct{}{}
	img, err := c.fetch(ctx, name)
	<-c.sem

	ttl := skinTTL
	if err != nil {
		img, ttl = generatedHead(name), skinFailTTL
		// Nick sem conta ou sem skin própria é normal; erro de rede não é
		// (ex.: sem internet, DNS, ou imagem sem certificados de CA).
		var nf notFoundError
		if errors.Is(err, errNoSkin) || errors.As(err, &nf) {
			c.log.Debug("skin: usando carinha gerada", "player", name, "motivo", err)
		} else {
			c.log.Warn("skin: não consegui buscar na Mojang, usando carinha gerada", "player", name, "err", err)
		}
	}
	c.mu.Lock()
	if len(c.items) >= skinMaxItems {
		now := time.Now()
		for k, e := range c.items {
			if now.After(e.expires) || len(c.items) >= skinMaxItems {
				delete(c.items, k)
			}
		}
	}
	c.items[key] = skinEntry{png: img, expires: time.Now().Add(ttl)}
	c.mu.Unlock()
	return img
}

var errNoSkin = errors.New("sem skin própria")

// notFoundError: a Mojang não conhece esse nick.
type notFoundError string

func (e notFoundError) Error() string { return "não encontrado: " + string(e) }

func (c *skinCache) fetch(ctx context.Context, name string) ([]byte, error) {
	var profile struct {
		ID string `json:"id"`
	}
	if err := c.getJSON(ctx, c.profileURL+url.PathEscape(name), &profile); err != nil {
		return nil, err
	}
	if !validUUID.MatchString(profile.ID) {
		return nil, errNoSkin
	}

	var session struct {
		Properties []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"properties"`
	}
	if err := c.getJSON(ctx, c.sessionURL+profile.ID, &session); err != nil {
		return nil, err
	}
	var skinURL string
	for _, prop := range session.Properties {
		if prop.Name != "textures" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(prop.Value)
		if err != nil {
			return nil, err
		}
		var tex struct {
			Textures struct {
				Skin struct {
					URL string `json:"url"`
				} `json:"SKIN"`
			} `json:"textures"`
		}
		if err := json.Unmarshal(raw, &tex); err != nil {
			return nil, err
		}
		skinURL = tex.Textures.Skin.URL
	}
	u, err := url.Parse(skinURL)
	if err != nil || skinURL == "" || u.Hostname() != c.textureHost {
		return nil, errNoSkin // sem skin própria (Steve/Alex) ou endereço estranho
	}
	if u.Scheme == "http" && c.textureHost == "textures.minecraft.net" {
		u.Scheme = "https"
	}

	body, err := c.get(ctx, u.String())
	if err != nil {
		return nil, err
	}
	skin, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return cropHead(skin)
}

func (c *skinCache) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "portalframe")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusNoContent {
		return nil, notFoundError(u)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, skinMaxBytes))
}

func (c *skinCache) getJSON(ctx context.Context, u string, v any) error {
	b, err := c.get(ctx, u)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// cropHead recorta o rosto (8,8) e põe por cima a camada do chapéu (40,8).
func cropHead(skin image.Image) ([]byte, error) {
	b := skin.Bounds()
	if b.Dx() != 64 || (b.Dy() != 64 && b.Dy() != 32) {
		return nil, fmt.Errorf("skin com tamanho inesperado %dx%d", b.Dx(), b.Dy())
	}
	head := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	draw.Draw(head, head.Bounds(), skin, b.Min.Add(image.Pt(8, 8)), draw.Src)
	// Skins antigas às vezes preenchem a camada do chapéu toda de preto; o
	// jogo ignora uma camada sem nenhum pixel transparente, e aqui também.
	hat := b.Min.Add(image.Pt(40, 8))
	if !opaque(skin, image.Rectangle{Min: hat, Max: hat.Add(image.Pt(8, 8))}) {
		draw.Draw(head, head.Bounds(), skin, hat, draw.Over)
	}
	for i := 3; i < len(head.Pix); i += 4 {
		head.Pix[i] = 255 // o rosto é sempre opaco
	}
	var out bytes.Buffer
	if err := png.Encode(&out, head); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func opaque(img image.Image, r image.Rectangle) bool {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0xffff {
				return false
			}
		}
	}
	return true
}

// generatedHead desenha uma carinha 8x8 com cores derivadas do nick.
func generatedHead(name string) []byte {
	f := fnv.New32a()
	f.Write([]byte(strings.ToLower(name)))
	x := f.Sum32()

	hairs := []color.NRGBA{{0x3b, 0x27, 0x1a, 255}, {0x1c, 0x1b, 0x29, 255}, {0xa3, 0x3b, 0x20, 255}, {0xd9, 0x77, 0x36, 255}, {0x2b, 0x3a, 0x67, 255}, {0xe0, 0xc0, 0x6a, 255}, {0x4b, 0x2c, 0x6e, 255}, {0x26, 0x6b, 0x47, 255}}
	skins := []color.NRGBA{{0xc6, 0x9c, 0x72, 255}, {0xe6, 0xc2, 0xa5, 255}, {0xf2, 0xd0, 0xb6, 255}, {0xb8, 0x82, 0x5b, 255}, {0x8d, 0x5a, 0x3b, 255}, {0xe8, 0xc3, 0x9e, 255}}
	eyes := []color.NRGBA{{0x38, 0x58, 0xa8, 255}, {0x2f, 0x7d, 0x32, 255}, {0x8b, 0x4c, 0xe6, 255}, {0x17, 0x9f, 0xb1, 255}, {0x5d, 0x3a, 0x1a, 255}}
	hair := hairs[x%uint32(len(hairs))]
	skin := skins[(x>>3)%uint32(len(skins))]
	eye := eyes[(x>>6)%uint32(len(eyes))]
	white := color.NRGBA{0xff, 0xff, 0xff, 255}
	mouth := color.NRGBA{skin.R * 7 / 10, skin.G * 6 / 10, skin.B * 6 / 10, 255}

	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	fill := func(x0, y0, w, h int, c color.NRGBA) {
		draw.Draw(img, image.Rect(x0, y0, x0+w, y0+h), &image.Uniform{c}, image.Point{}, draw.Src)
	}
	fill(0, 0, 8, 8, hair)
	fill(0, 2, 8, 6, skin)
	if x&(1<<9) != 0 { // franja
		fill(0, 2, 3, 1, hair)
		fill(6, 2, 2, 1, hair)
	}
	fill(1, 4, 1, 1, white)
	fill(2, 4, 1, 1, eye)
	fill(5, 4, 1, 1, eye)
	fill(6, 4, 1, 1, white)
	fill(3, 6, 2, 1, mouth)

	var out bytes.Buffer
	png.Encode(&out, img)
	return out.Bytes()
}
