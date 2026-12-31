package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/config"
)

func cmdCaddyUpgrade(args []string) error {
	fs := flag.NewFlagSet("caddy-upgrade", flag.ContinueOnError)
	cfgPath := fs.String("config", "deploy.yaml", "path to the deploy YAML")
	if err := fs.Parse(args); err != nil {
		return err
	}
	f, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if f.CaddyServer == nil {
		return errors.New("caddy-upgrade: the deploy YAML has no caddy_server section with a version")
	}
	eng, _, err := f.Build("caddy-upgrade")
	if err != nil {
		return err
	}
	defer eng.Close()

	server, ok := eng.(interface {
		Connect(ctx context.Context) error
		CaddyTransport() (caddy.Transport, error)
	})
	if !ok {
		return fmt.Errorf("caddy-upgrade: engine %q cannot update Caddy", eng.Name())
	}
	ctx, cancel := signalAwareContext()
	defer cancel()
	if err := server.Connect(ctx); err != nil {
		return err
	}
	transport, err := server.CaddyTransport()
	if err != nil {
		return err
	}
	return caddy.UpgradeServer(ctx, transport, *f.CaddyServer, confirmUpgrade, func(message string) {
		fmt.Println(message)
	})
}

func confirmUpgrade(u caddy.Upgrade) bool {
	fmt.Printf("Caddy %s → %s\n\nAll sites on this server are briefly unreachable:\n", u.From, u.To)
	for _, site := range u.Sites {
		fmt.Printf("  %s\n", site)
	}
	if len(u.Unchecked) > 0 {
		fmt.Printf("\nCannot be checked afterwards, look at them yourself:\n  %s\n", strings.Join(u.Unchecked, "\n  "))
	}
	fmt.Print("\nUpdate now? Type yes: ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Println()
	return strings.TrimSpace(answer) == "yes"
}
