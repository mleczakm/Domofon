// Command domofon runs the Domofon web server and its administration commands.
//
//	domofon serve
//	domofon tenant-create <slug> "<name>" <manager e-mail> [allowed domain]
//	domofon tenant-admin <slug> <user e-mail>
//	domofon superadmin <user e-mail> "<first name>" "<last name>"
//	domofon backup <path>   (database copy; attachments to <path>.files/)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Europe/Warsaw inside a minimal container

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/config"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/push"
	"github.com/mleczakm/domofon/internal/store"
	"github.com/mleczakm/domofon/internal/web"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, os.Args[1:]); err != nil {
		log.Error("domofon", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, args []string) error {
	if len(args) > 0 && args[0] == "vapid-keys" { // needs neither the configuration nor the database
		pub, priv, err := push.GenerateKeys()
		if err != nil {
			return err
		}
		fmt.Printf("VAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\n", pub, priv)
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if dir := filepath.Dir(cfg.DatabasePath); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	st, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer st.Close()
	if cfg.FilesDir != "" {
		st.FilesDir = cfg.FilesDir
	}
	if err := os.MkdirAll(st.FilesDir, 0o750); err != nil {
		return err
	}

	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve":
		return serve(ctx, log, cfg, st)
	case "tenant-create":
		return tenantCreate(ctx, st, args)
	case "tenant-admin":
		return tenantAdmin(ctx, st, args)
	case "superadmin":
		return superadmin(ctx, st, args)
	case "dev-seed":
		return devSeed(ctx, cfg, st)
	case "restore-check":
		if len(args) != 1 {
			return errors.New("usage: domofon restore-check <backup>")
		}
		rep, err := store.RestoreCheck(ctx, args[0])
		if err != nil {
			return err
		}
		fmt.Printf("integrity: %s, foreign key problems: %d, attachments read: %d/%d\n", rep.Integrity, rep.ForeignKeyIssues, rep.AttachmentsRead, rep.Attachments)
		for _, p := range rep.Problems {
			fmt.Println("problem:", p)
		}
		if !rep.OK() {
			return errors.New("the backup did not pass the check")
		}
		return nil
	case "retention-preview":
		n, err := st.PurgeRawMail(ctx, cfg.RawMailRetentionDays, true)
		if err != nil {
			return err
		}
		fmt.Printf("raw messages that would be emptied (older than %d days): %d\n", cfg.RawMailRetentionDays, n)
		return nil
	case "demo-reset":
		if err := st.ResetDemo(ctx); err != nil {
			return err
		}
		fmt.Println("demonstration community reset")
		return nil
	case "backup":
		if len(args) != 1 {
			return errors.New("usage: domofon backup <path>")
		}
		if err := st.Backup(ctx, args[0]); err != nil {
			return err
		}
		// the attachments go next to the database copy: <path>.files/
		n, err := st.BackupFiles(ctx, args[0]+".files")
		if err != nil {
			return err
		}
		var size int64
		if fi, err := os.Stat(args[0]); err == nil {
			size = fi.Size()
		}
		if err := st.RecordBackup(ctx, size, n); err != nil {
			return err
		}
		fmt.Printf("database copy %s, %d attachment files in %s.files\n", args[0], n, args[0])
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func serve(ctx context.Context, log *slog.Logger, cfg config.Config, st *store.Store) error {
	srv, err := web.New(cfg, st, log)
	if err != nil {
		return err
	}
	if err := srv.EnsureSuperadmin(ctx, cfg.SuperadminEmail, cfg.SuperadminName); err != nil {
		return err
	}
	if !cfg.SMTP.Enabled() {
		log.Warn("SMTP_HOST not set: e-mails are only written to the log")
	}
	sender := &mail.Sender{Store: st, SMTP: cfg.SMTP, DailyLimit: cfg.MailDailyLimit, Log: log, Wake: srv.WakeMail, LastOK: srv.MailSent, OnResult: srv.OnMailResult, Frame: srv.MailFrame}
	go sender.Run(ctx)
	go srv.RunDispatcher(ctx)
	go srv.RunJobs(ctx)
	go srv.RunReminders(ctx)
	go srv.RunDigest(ctx)
	go srv.RunRetention(ctx)
	go srv.RunAnnouncements(ctx)
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			if err := st.Cleanup(ctx); err != nil && ctx.Err() == nil {
				log.Error("cleanup", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// no WriteTimeout: live updates use long-lived Server-Sent Events streams
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "base_url", cfg.BaseURL.String(), "version", version)
		errc <- httpSrv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return httpSrv.Shutdown(shutdown)
}

func tenantCreate(ctx context.Context, st *store.Store, args []string) error {
	if len(args) < 3 {
		return errors.New(`usage: domofon tenant-create <slug> "<name>" <manager e-mail> [allowed domain]`)
	}
	if !web.ValidSlug(args[0]) {
		return fmt.Errorf("invalid or reserved slug %q (a-z, 0-9, -)", args[0])
	}
	t := store.Tenant{Slug: args[0], Name: args[1], ManagerEmails: args[2]}
	if len(args) > 3 {
		t.AllowedSenderDomains = args[3]
	}
	t, err := st.CreateTenant(ctx, t)
	if err != nil {
		return err
	}
	fmt.Printf("created community %s (id %d)\n", t.Slug, t.ID)
	return nil
}

func tenantAdmin(ctx context.Context, st *store.Store, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: domofon tenant-admin <slug> <user e-mail>")
	}
	t, err := st.TenantBySlug(ctx, args[0])
	if err != nil {
		return fmt.Errorf("community %s: %w", args[0], err)
	}
	u, err := st.UserByEmail(ctx, args[1])
	if err != nil {
		return fmt.Errorf("user %s: %w", args[1], err)
	}
	if _, err := st.Membership(ctx, t.ID, u.ID); errors.Is(err, store.ErrNotFound) {
		return errors.New("the user must first register in this community")
	}
	if err := st.SetMemberAdmin(ctx, t.ID, u.ID, true); err != nil {
		return err
	}
	fmt.Printf("%s administers %s\n", u.Email, t.Slug)
	return nil
}

// superadmin creates (or promotes) an account that manages every community and prints a one-time password.
func superadmin(ctx context.Context, st *store.Store, args []string) error {
	if len(args) < 1 {
		return errors.New(`usage: domofon superadmin <e-mail> ["<first name>" "<last name>"]`)
	}
	u, err := st.UserByEmail(ctx, args[0])
	password := ""
	if errors.Is(err, store.ErrNotFound) {
		if len(args) < 3 {
			return errors.New("new account: give first and last name")
		}
		password = auth.RandomToken(12)
		hash, err := auth.HashPassword(password)
		if err != nil {
			return err
		}
		u, err = st.CreateUser(ctx, store.User{Email: args[0], FirstName: args[1], LastName: strings.Join(args[2:], " "), PasswordHash: hash})
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := st.MarkVerified(ctx, u.ID); err != nil {
		return err
	}
	if err := st.SetSuperadmin(ctx, u.ID, true); err != nil {
		return err
	}
	fmt.Printf("%s is a superadmin\n", u.Email)
	if password != "" {
		fmt.Printf("temporary password: %s (change it at /haslo)\n", password)
	}
	return nil
}
