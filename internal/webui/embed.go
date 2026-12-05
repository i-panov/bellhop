// Package webui отдаёт встроенную SPA и поддерживает history-fallback.
package webui

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// resolution — решение обработчика о том, что отдать на запрошенный путь.
type resolution int

const (
	// resolveNotFound — отдать 404.
	resolveNotFound resolution = iota
	// resolveFile — отдать существующий файл из ФС.
	resolveFile
	// resolveIndex — отдать index.html (корень или SPA-fallback).
	resolveIndex
)

const (
	// assetPrefix — префикс хешированных ассетов сборки.
	assetPrefix = "/assets/"
	// apiPrefix — префикс API; SPA его не обслуживает.
	apiPrefix = "/api"

	// cacheImmutable — заголовок для хешированных ассетов.
	cacheImmutable = "public, max-age=31536000, immutable"
	// cacheNoCache — заголовок для index.html, service worker и манифеста.
	cacheNoCache = "no-cache"
	// contentSecurityPolicy — SPA не грузит ничего со стороны; inline-стили
	// нужны Tailwind и uPlot, inline-скриптов в сборке нет.
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; object-src 'none'; base-uri 'none'; " +
		"form-action 'self'; frame-ancestors 'none'"
)

//go:embed all:dist
var files embed.FS

func init() {
	// Регистрация MIME-типа на старте не может провалиться для валидной
	// пары расширение/тип, поэтому ошибка означает программную ошибку.
	if err := mime.AddExtensionType(".webmanifest", "application/manifest+json"); err != nil {
		panic(err)
	}
}

// Handler отдаёт встроенную сборку фронтенда.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}

	return newHandler(sub)
}

// newHandler собирает обработчик SPA поверх произвольной ФС: встроенного
// диста в проде и fstest.MapFS в тестах.
func newHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)

			return
		}

		if r.URL.Path == apiPrefix || strings.HasPrefix(r.URL.Path, apiPrefix+"/") {
			http.NotFound(w, r)

			return
		}

		clean := path.Clean(r.URL.Path)
		kind, immutable := resolve(fsys, clean)

		switch kind {
		case resolveNotFound:
			http.NotFound(w, r)

			return
		case resolveIndex:
			w.Header().Set("Cache-Control", cacheNoCache)
			r.URL.Path = "/"
		default:
			cache := cacheNoCache
			if immutable {
				cache = cacheImmutable
			}
			w.Header().Set("Cache-Control", cache)
		}

		fileServer.ServeHTTP(w, r)
	})
}

// resolve решает, что отдавать на путь: файл из ФС, index.html или 404.
func resolve(fsys fs.FS, clean string) (resolution, bool) {
	if clean == "/" {
		return resolveIndex, false
	}

	name := strings.TrimPrefix(clean, "/")
	info, err := fs.Stat(fsys, name)

	switch {
	case err != nil:
		// Отсутствующий файл с расширением или любой путь /assets/* — это
		// 404: иначе клиент получил бы HTML вместо ожидаемого ассета.
		if strings.HasPrefix(clean, assetPrefix) || path.Ext(clean) != "" {
			return resolveNotFound, false
		}

		return resolveIndex, false
	case info.IsDir():
		// Листинг каталогов не нужен и раскрывает структуру сборки.
		return resolveNotFound, false
	default:
		return resolveFile, strings.HasPrefix(clean, assetPrefix)
	}
}
