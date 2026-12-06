package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"syscall"

	"github.com/devcockpit/devcockpit/internal/config"
	"github.com/devcockpit/devcockpit/internal/security"
)

var tryCloudflareURLRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

// extractTryCloudflareURL returns the first *.trycloudflare.com HTTPS URL found in line, or "".
func extractTryCloudflareURL(line string) string {
	return tryCloudflareURLRe.FindString(line)
}

func isConfigInitialized() bool {
	dir, err := config.Dir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "config.json"))
	return err == nil
}

func printCloudflaredInstallHelp() {
	fmt.Fprintln(os.Stderr, "Error: 'cloudflared' was not found in your PATH.")
	fmt.Fprintln(os.Stderr, "Install Cloudflare Tunnel first:")
	switch runtime.GOOS {
	case "darwin":
		fmt.Fprintln(os.Stderr, "  brew install cloudflared")
	case "windows":
		fmt.Fprintln(os.Stderr, "  winget install Cloudflare.cloudflared")
	default:
		fmt.Fprintln(os.Stderr, "  curl -fsSL https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64.deb -o /tmp/cloudflared.deb && sudo dpkg -i /tmp/cloudflared.deb")
	}
}

func runOnline(args []string) {
	fs := flag.NewFlagSet("online", flag.ExitOnError)
	listenFlag := fs.String("listen", "127.0.0.1:7433", "local Web UI listen address")
	forceInit := fs.Bool("init", false, "run setup wizard even if already initialized")
	noInit := fs.Bool("no-init", false, "skip setup wizard even on first run")
	verbose := fs.Bool("verbose", false, "stream raw cloudflared tunnel logs")
	_ = fs.Parse(args)

	if *forceInit || (!*noInit && !isConfigInitialized()) {
		runInit()
		fmt.Println()
	}

	if _, err := exec.LookPath("cloudflared"); err != nil {
		printCloudflaredInstallHelp()
		os.Exit(1)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	runDaemon(ctx, cancel, daemonOptions{
		listenAddr: *listenFlag,
		relayURL:   "",
		relaySet:   true,
		onReady: func(dCtx context.Context, actualAddr string, pairing *security.Pairing) {
			fmt.Println("Starting Cloudflare Quick Tunnel...")
			if err := startCloudflaredTunnel(dCtx, actualAddr, *verbose, func(tunnelURL string) {
				onlineURL := pairing.PairingURL(tunnelURL)
				fmt.Printf("\nOnline Web UI (Noise NK E2EE): %s\n", onlineURL)
				fmt.Printf("Pairing code (single-use, 5m, 5 attempts max): %s\n", pairing.Code)
				fmt.Println("Press Ctrl+C to stop both devcockpit and the Cloudflare tunnel.")
			}); err != nil && dCtx.Err() == nil {
				fmt.Fprintf(os.Stderr, "Cloudflare tunnel exited: %v\n", err)
			}
		},
	})
}

func startCloudflaredTunnel(ctx context.Context, localAddr string, verbose bool, onURL func(string)) error {
	cmd := exec.CommandContext(ctx, "cloudflared", "tunnel", "--url", "http://"+localAddr)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var once sync.Once
	var wg sync.WaitGroup
	scan := func(r io.Reader) {
		defer wg.Done()
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			line := scanner.Text()
			if verbose {
				fmt.Fprintln(os.Stderr, "[cloudflared]", line)
			}
			if u := extractTryCloudflareURL(line); u != "" {
				once.Do(func() {
					if onURL != nil {
						onURL(u)
					}
				})
			}
		}
	}

	wg.Add(2)
	go scan(stdout)
	go scan(stderr)

	wg.Wait()
	return cmd.Wait()
}
