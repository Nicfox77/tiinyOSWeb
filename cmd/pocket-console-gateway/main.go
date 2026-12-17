// Command pocket-console-gateway serves the native pre-unlock entry point.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"pocket-console/internal/bootgateway"
)

var version = "0.3.4-audio"

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "listen address")
	maintenance := flag.String("maintenance-backend", "", "optional independent loopback maintenance service")
	inference := flag.String("inference-backend", "", "optional private loopback inference gateway")
	backend := flag.String("backend", "http://127.0.0.1:8431", "existing Pocket Console HTTP origin")
	auth := flag.String("auth-url", "http://127.0.0.1:6666", "native authd HTTP origin")
	names := flag.String("public-hosts", "", "additional permitted DNS hostnames, comma separated; local interface IPs are automatic")
	httpsAddr := flag.String("https-addr", "", "optional native HTTPS listen address")
	pem := flag.String("tls-pem", "", "combined certificate chain and private key PEM; reloaded per TLS handshake")
	webuiAddr := flag.String("webui-addr", "", "optional HTTPS Open WebUI listener")
	webuiBackend := flag.String("webui-backend", "http://127.0.0.1:8080", "loopback Open WebUI backend")
	audioAddr := flag.String("audio-addr", "", "optional HTTPS Pocket Audio listener")
	audioBackend := flag.String("audio-backend", "http://127.0.0.1:18499", "loopback standalone audio app")
	check := flag.Bool("check-config", false, "validate configuration without listening or contacting the device")
	showVersion := flag.Bool("version", false, "show version and exit")
	owner := flag.Int("access-owner", 0, "enable private HTTPS access control for this owner UID")
	access := flag.String("access", "ssh", "initial network access mode")
	flag.Parse()
	if *showVersion {
		fmt.Println("pocket-console-gateway", version)
		return
	}
	port, err := bootgateway.ListenPort(*addr)
	if err != nil {
		log.Fatal(err)
	}
	native, err := bootgateway.NewNative(*auth)
	if err != nil {
		log.Fatal(err)
	}
	allowed := bootgateway.LocalHostPolicy(port, strings.Split(*names, ","))
	if (*httpsAddr == "") != (*pem == "") {
		log.Fatal("https-addr and tls-pem must be supplied together")
	}
	var tlsConfig *tls.Config
	if *httpsAddr != "" {
		tlsPort, err := bootgateway.ListenPort(*httpsAddr)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := tls.LoadX509KeyPair(*pem, *pem); err != nil {
			log.Fatal("cannot load TLS certificate/key")
		}
		tlsAllowed := bootgateway.LocalHostPolicy(tlsPort, strings.Split(*names, ","))
		httpAllowed := allowed
		allowed = func(host string) bool { return httpAllowed(host) || tlsAllowed(host) }
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			certificate, err := tls.LoadX509KeyPair(*pem, *pem)
			return &certificate, err
		}}
	}
	gateway, err := bootgateway.New(bootgateway.Config{Device: native, Backend: *backend,
		AllowedHost: allowed, Version: version, InferenceBackend: *inference, MaintenanceBackend: *maintenance})
	if err != nil {
		log.Fatal(err)
	}
	var appHandler http.Handler
	if *webuiAddr != "" {
		if tlsConfig == nil {
			log.Fatal("Open WebUI HTTPS requires the TLS listener and certificate")
		}
		appPort, err := bootgateway.ListenPort(*webuiAddr)
		if err != nil {
			log.Fatal(err)
		}
		appHandler, err = bootgateway.NewAppProxy(*webuiBackend, bootgateway.LocalHostPolicy(appPort, strings.Split(*names, ",")))
		if err != nil {
			log.Fatal(err)
		}
	}
	var audioHandler http.Handler
	if *audioAddr != "" {
		if tlsConfig == nil {
			log.Fatal("Pocket Audio requires HTTPS")
		}
		p, e := bootgateway.ListenPort(*audioAddr)
		if e != nil {
			log.Fatal(e)
		}
		audioHandler, e = bootgateway.NewAudioProxy(*audioBackend, bootgateway.LocalHostPolicy(p, strings.Split(*names, ",")))
		if e != nil {
			log.Fatal(e)
		}
	}
	if *check {
		fmt.Println("gateway configuration valid")
		return
	}
	server := &http.Server{Addr: *addr, Handler: gateway, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 35 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *owner != 0 {
		if err := startAccess(ctx, *owner, *access, native, *backend); err != nil {
			log.Fatal(err)
		}
	}
	errorsCh := make(chan error, 4)
	go func() { errorsCh <- server.ListenAndServe() }()
	var httpsServer *http.Server
	if tlsConfig != nil {
		httpsServer = &http.Server{Addr: *httpsAddr, Handler: gateway, TLSConfig: tlsConfig,
			ReadHeaderTimeout: server.ReadHeaderTimeout, ReadTimeout: server.ReadTimeout,
			WriteTimeout: server.WriteTimeout, IdleTimeout: server.IdleTimeout,
			MaxHeaderBytes: server.MaxHeaderBytes, ErrorLog: server.ErrorLog}
		go func() { errorsCh <- httpsServer.ListenAndServeTLS("", "") }()
		log.Printf("Native HTTPS listening on %s", *httpsAddr)
	}
	var appServer *http.Server
	if appHandler != nil {
		appServer = &http.Server{Addr: *webuiAddr, Handler: appHandler, TLSConfig: tlsConfig, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 120 * time.Second}
		go func() { errorsCh <- appServer.ListenAndServeTLS("", "") }()
	}
	var audioServer *http.Server
	if audioHandler != nil {
		audioServer = &http.Server{Addr: *audioAddr, Handler: audioHandler, TLSConfig: tlsConfig, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 35 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 16384}
		go func() { errorsCh <- audioServer.ListenAndServeTLS("", "") }()
	}
	log.Printf("Pocket Console gateway %s listening on %s", version, *addr)
	select {
	case err := <-errorsCh:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("gateway listener stopped")
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
		if audioServer != nil {
			_ = audioServer.Shutdown(shutdown)
		}
		if appServer != nil {
			_ = appServer.Shutdown(shutdown)
		}
		if httpsServer != nil {
			_ = httpsServer.Shutdown(shutdown)
		}
	}
}
