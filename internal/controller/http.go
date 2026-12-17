package controller

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strings"
)

type Overview struct {
	Version               string `json:"version"`
	Project               string `json:"project"`
	BackupDirectory       string `json:"backupDirectory"`
	ProjectLocked         bool   `json:"projectLocked"`
	BackupDirectoryLocked bool   `json:"backupDirectoryLocked"`
}

// Handler requires one operator credential on both the UI and the API.
// Requests must arrive on localhost or a private, trusted TLS ingress.
func Handler(web fs.FS, overview Overview, token string) (http.Handler, error) {
	return handler(web, overview, token, nil)
}

func handler(web fs.FS, overview Overview, token string, settings *settingsEndpoints) (http.Handler, error) {
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, errors.New("operator credential must contain 32 to 256 bytes")
	}
	entry, err := fs.Stat(web, "index.html")
	if err != nil || !entry.Mode().IsRegular() {
		return nil, errors.New("UI build missing index.html")
	}
	expected := sha256.Sum256([]byte(token))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		if settings != nil {
			settings.overview(w, r)
			return
		}
		respondJSON(w, http.StatusOK, overview)
	})
	if settings != nil {
		mux.HandleFunc("PUT /api/v1/settings", settings.put)
		mux.HandleFunc("GET /api/v1/activity", settings.activity)
		if settings.inventory != nil {
			settings.inventory.routes(mux)
		}
	}
	mux.HandleFunc("GET /assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := "assets/" + r.PathValue("name")
		f, err := fs.Stat(web, name)
		if err != nil || !fs.ValidPath(name) || !f.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, web, name)
	})
	mux.HandleFunc("GET /logo.svg", func(w http.ResponseWriter, r *http.Request) {
		const name = "logo.svg"
		f, err := fs.Stat(web, name)
		if err != nil || !f.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		http.ServeFileFS(w, r, web, name)
	})
	page := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "index.html")
	}
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /guide", page)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		user, password, ok := r.BasicAuth()
		received := sha256.Sum256([]byte(password))
		match := subtle.ConstantTimeCompare(received[:], expected[:])
		if !ok || user != "operator" || match != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Pangolin Backup", charset="UTF-8"`)
			http.Error(w, "Operator sign-in required", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "Unable to prepare response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		return // A disconnected client cannot receive a second response.
	}
}
