// Command penpot-git keeps Penpot designs in a Git repository.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mpge/penpot-git/config"
	"github.com/mpge/penpot-git/gitsync"
	"github.com/mpge/penpot-git/panel"
	"github.com/mpge/penpot-git/penpot"
)

const usage = `penpot-git keeps Penpot designs in a Git repository.

  penpot-git sync [message]        export, commit and push once
  penpot-git serve                 run on a schedule, with the Penpot panel
  penpot-git pack <folder> <file>  rebuild a .penpot file for importing

Settings come from the environment. See docs/configuration.md.
`

func main() {
	if gitsync.Askpass() {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "penpot-git:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	switch {
	case args[0] == "pack" && len(args) == 3:
		return gitsync.Pack(args[1], args[2])
	case args[0] == "sync" && len(args) <= 2:
		syncer, _, err := build()
		if err != nil {
			return err
		}
		message := ""
		if len(args) == 2 {
			message = args[1]
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
		defer cancel()
		res, err := syncer.Sync(ctx, message)
		if err != nil {
			return err
		}
		fmt.Println(res)
		return nil
	case args[0] == "serve" && len(args) == 1:
		return serve(ctx)
	}
	fmt.Print(usage)
	return errors.New("unknown command")
}

func build() (*gitsync.Syncer, string, error) {
	base, err := config.Required("PENPOT_URL")
	if err != nil {
		return nil, "", err
	}
	token, err := config.RequiredSecret("PENPOT_TOKEN")
	if err != nil {
		return nil, "", err
	}
	client, err := penpot.New(base, token)
	if err != nil {
		return nil, "", err
	}
	opts, err := config.Git(config.Get("DATA_DIR", "data"))
	if err != nil {
		return nil, "", err
	}
	if opts.AllowEmpty, err = config.Bool("ALLOW_EMPTY"); err != nil {
		return nil, "", err
	}
	syncer, err := gitsync.New(client, opts)
	return syncer, base, err
}

func serve(ctx context.Context) error {
	syncer, base, err := build()
	if err != nil {
		return err
	}
	password, err := config.RequiredSecret("PANEL_PASSWORD")
	if err != nil {
		return err
	}
	public, err := config.Required("PANEL_URL")
	if err != nil {
		return err
	}
	schedule, err := panel.ParseSchedule(config.Get("SCHEDULE", "03:00"))
	if err != nil {
		return err
	}
	proxies, err := panel.ParseProxies(config.Get("TRUSTED_PROXIES", ""))
	if err != nil {
		return err
	}
	server, err := panel.New(panel.Options{
		Name:           "Penpot Git",
		Description:    "Commit your Penpot designs to Git.",
		Action:         "Commit now",
		Message:        true,
		HistoryName:    "Commits",
		PublicURL:      public,
		PenpotURL:      base,
		Password:       password,
		TrustedProxies: proxies,
		MinInterval:    30 * time.Second,
		Schedule:       schedule,
		Run: func(ctx context.Context, message string) (string, error) {
			res, err := syncer.Sync(ctx, message)
			if err != nil {
				return "", err
			}
			return res.String(), nil
		},
		History: func(ctx context.Context) ([]panel.Item, error) {
			commits, err := syncer.Log(ctx, 30)
			if err != nil {
				return nil, err
			}
			items := make([]panel.Item, len(commits))
			for i, c := range commits {
				items[i] = panel.Item{ID: c.Hash, Title: c.Subject, Detail: c.Hash[:7], Time: c.Time}
			}
			return items, nil
		},
	})
	if err != nil {
		return err
	}
	return server.Listen(ctx, config.Get("LISTEN", ":8090"))
}
