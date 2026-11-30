// Command serve hosts the built camera page for a browser on this machine or,
// given a TLS certificate, for a phone on the same network. A browser offers
// the camera only to a secure origin: localhost, or HTTPS with a certificate
// the device trusts.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// maxReport bounds one report from the page.
const maxReport = 1 << 20

func main() {
	dir := flag.String("dir", "bin/page", "directory holding the built page")
	addr := flag.String("addr", "", "listen address (default 127.0.0.1:8091, or :8443 with -cert)")
	cert := flag.String("cert", "", "TLS certificate file, to serve HTTPS to other devices")
	key := flag.String("key", "", "TLS private key file")
	reports := flag.String("reports", "", "file to append the page's reports to, one JSON object per line")
	flag.Parse()
	if (*cert == "") != (*key == "") {
		log.Fatal("serve: -cert and -key go together")
	}
	server := &http.Server{
		Addr:              *addr,
		Handler:           handler(*dir, *reports, 16<<20),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if *cert == "" {
		// Without TLS only this machine can use the camera, so listen
		// only here.
		if server.Addr == "" {
			server.Addr = "127.0.0.1:8091"
		}
		log.Printf("serve: http://%s/", server.Addr)
		log.Fatal(server.ListenAndServe())
	}
	if server.Addr == "" {
		server.Addr = ":8443"
	}
	_, port, _ := net.SplitHostPort(server.Addr)
	log.Printf("serve: https on %s, open https://<the certificate's name>:%s/", server.Addr, port)
	log.Fatal(server.ListenAndServeTLS(*cert, *key))
}

// handler serves the page from dir. When reports names a file, POST /report
// appends the JSON body to it as one line, until the file reaches limit bytes.
func handler(dir, reports string, limit int64) http.Handler {
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
	files := http.FileServer(http.Dir(dir))
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("/report", func(w http.ResponseWriter, r *http.Request) {
		if reports == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST a report", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, min(maxReport, limit)))
		if err != nil {
			if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
				http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "unreadable report", http.StatusBadRequest)
			return
		}
		var line bytes.Buffer
		if json.Compact(&line, body) != nil {
			http.Error(w, "report is not JSON", http.StatusBadRequest)
			return
		}
		line.WriteByte('\n')
		mu.Lock()
		defer mu.Unlock()
		if status := appendLine(reports, line.Bytes(), limit); status != http.StatusNoContent {
			http.Error(w, http.StatusText(status), status)
			return
		}
		log.Printf("serve: saved a report from %s", r.RemoteAddr)
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func appendLine(path string, line []byte, limit int64) int {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return http.StatusInternalServerError
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return http.StatusInternalServerError
	}
	if info.Size()+int64(len(line)) > limit {
		return http.StatusInsufficientStorage
	}
	if _, err := f.Write(line); err != nil {
		return http.StatusInternalServerError
	}
	return http.StatusNoContent
}
