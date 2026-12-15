package panel

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

// fakeMojang imita as três chamadas: perfil, sessão (texturas) e a imagem da skin.
func fakeMojang(t *testing.T) (*skinCache, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/profile/Steve":
			fmt.Fprint(w, `{"id":"0123456789abcdef0123456789abcdef","name":"Steve"}`)
		case "/session/0123456789abcdef0123456789abcdef":
			tex := fmt.Sprintf(`{"textures":{"SKIN":{"url":"%s/texture/abc"}}}`, srv.URL)
			fmt.Fprintf(w, `{"properties":[{"name":"textures","value":"%s"}]}`, base64.StdEncoding.EncodeToString([]byte(tex)))
		case "/texture/abc":
			skin := image.NewNRGBA(image.Rect(0, 0, 64, 64))
			for y := 8; y < 16; y++ {
				for x := 8; x < 16; x++ {
					skin.Set(x, y, color.NRGBA{200, 10, 10, 255}) // rosto vermelho
				}
			}
			skin.Set(40, 8, color.NRGBA{10, 10, 200, 255}) // um pixel do chapéu
			png.Encode(w, skin)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := newSkinCache(slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.profileURL = srv.URL + "/profile/"
	c.sessionURL = srv.URL + "/session/"
	u, _ := url.Parse(srv.URL)
	c.textureHost = u.Hostname()
	return c, &hits
}

func decodeHead(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 8 || img.Bounds().Dy() != 8 {
		t.Fatalf("cabeça com tamanho %v", img.Bounds())
	}
	return img
}

func TestSkinHeadFromMojang(t *testing.T) {
	c, hits := fakeMojang(t)
	img := decodeHead(t, c.head(context.Background(), "Steve"))
	if r, g, b, _ := img.At(3, 3).RGBA(); r>>8 != 200 || g>>8 != 10 || b>>8 != 10 {
		t.Fatalf("rosto errado: %d %d %d", r>>8, g>>8, b>>8)
	}
	if _, _, b, _ := img.At(0, 0).RGBA(); b>>8 != 200 {
		t.Fatal("camada do chapéu não foi aplicada")
	}
	before := hits.Load()
	c.head(context.Background(), "steve") // mesmo nick, outra caixa: vem do cache
	if hits.Load() != before {
		t.Fatal("deveria ter usado o cache")
	}
}

func TestSkinHeadFallback(t *testing.T) {
	c, _ := fakeMojang(t)
	a := c.head(context.Background(), "NinguemExiste")
	decodeHead(t, a)
	if !bytes.Equal(a, generatedHead("NinguemExiste")) {
		t.Fatal("nick sem skin deveria cair na carinha gerada")
	}
	if bytes.Equal(generatedHead("Alex"), generatedHead("Notch")) {
		t.Fatal("nicks diferentes deveriam gerar carinhas diferentes")
	}

	// Skin hospedada fora do host permitido não é baixada.
	c.textureHost = "textures.minecraft.net"
	if _, err := c.fetch(context.Background(), "Steve"); err == nil {
		t.Fatal("aceitou skin de outro host")
	}
}
