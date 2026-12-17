// Native maintenance has a fixed command boundary and no web shell.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"pocket-console/internal/maintenance"
	"strings"
	"time"
)

var version = "0.1.6-maintenance"

func main() {
	config := flag.String("config", "/var/lib/pocket-console-maintenance/config.json", "root-owned installation configuration")
	show := flag.Bool("version", false, "version")
	flag.Parse()
	if *show {
		fmt.Println("pocket-console-maintenance", version)
		return
	}
	if os.Geteuid() != 0 {
		log.Fatal("native maintenance requires its installed service")
	}
	s, e := maintenance.Load(*config, version)
	if e != nil {
		log.Fatal("maintenance configuration unavailable: ", e)
	}
	server := &http.Server{Addr: "127.0.0.1:18498", Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 90 * time.Second, WriteTimeout: 100 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	if e = server.ListenAndServe(); e != nil && !strings.Contains(e.Error(), "Server closed") {
		log.Fatal("maintenance listener stopped")
	}
}
