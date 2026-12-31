// Command codebay-relay runs a self-hosted CodeBay phone relay. Desktops dial
// outbound WebSockets to this server; phones talk HTTPS to /r/<computer-id>/.
package relaycmd

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/codebay-labs/codebay-go/internal/relay"
)

func Run(args []string) {
	flags := flag.NewFlagSet("codebay relay", flag.ExitOnError)
	listen := flags.String("listen", ":8787", "address to listen on")
	key := flags.String("key", os.Getenv("CODEBAY_RELAY_KEY"), "shared relay key configured on desktops")
	cert := flags.String("tls-cert", "", "TLS certificate file (optional; use a TLS proxy otherwise)")
	keyFile := flags.String("tls-key", "", "TLS private key file")
	_ = flags.Parse(args)
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "codebay relay: unexpected argument")
		os.Exit(2)
	}
	if *key == "" {
		fmt.Fprintln(os.Stderr, "codebay-relay: -key or CODEBAY_RELAY_KEY is required")
		os.Exit(2)
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           relay.NewServer(*key),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	var err error
	if *cert != "" || *keyFile != "" {
		if *cert == "" || *keyFile == "" {
			fmt.Fprintln(os.Stderr, "codebay-relay: both -tls-cert and -tls-key are required")
			os.Exit(2)
		}
		err = srv.ListenAndServeTLS(*cert, *keyFile)
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatalf("codebay-relay stopped: %v", err)
	}
}
