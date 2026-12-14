package panel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// staticFile é um arquivo do painel já carregado, com o ETag calculado.
type staticFile struct {
	body        []byte
	etag        string
	contentType string
}

// staticFiles serve os arquivos embutidos do painel sem o problema de cache
// velho: arquivos embutidos não têm data de modificação, então o navegador
// chutava por quanto tempo guardar e podia juntar um app.js antigo com um
// index.html novo depois de uma atualização.
//
// Por isso: o index.html aponta para "app.js?v=<hash>" (cada versão tem um
// endereço próprio), e tudo vai com "Cache-Control: no-cache" + ETag, então
// o navegador sempre confere e só baixa de novo o que mudou (304 no resto).
type staticFiles map[string]staticFile

func loadStatic(root fs.FS) (staticFiles, error) {
	files := staticFiles{}
	hashes := map[string]string{}
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		hashes[p] = hex.EncodeToString(sum[:])[:12]
		files["/"+p] = staticFile{body: b}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Coloca a versão nos endereços que o index.html usa.
	if idx, ok := files["/index.html"]; ok {
		body := idx.body
		for p, h := range hashes {
			if p == "index.html" {
				continue
			}
			for _, attr := range []string{`src="`, `href="`} {
				body = bytes.ReplaceAll(body, []byte(attr+p+`"`), []byte(attr+p+"?v="+h+`"`))
			}
		}
		files["/index.html"] = staticFile{body: body}
	}

	for p, f := range files {
		sum := sha256.Sum256(f.body)
		f.etag = `"` + hex.EncodeToString(sum[:])[:16] + `"`
		f.contentType = mime.TypeByExtension(path.Ext(p))
		if f.contentType == "" {
			f.contentType = "application/octet-stream"
		}
		files[p] = f
	}
	return files, nil
}

func (s staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/" {
		p = "/index.html"
	}
	f, ok := s[p]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", f.etag)
	for _, tag := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimSpace(tag) == f.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if r.Method == http.MethodHead {
		return
	}
	w.Write(f.body)
}
