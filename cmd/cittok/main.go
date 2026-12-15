// Command cittok runs the CITtok server and its admin commands.
//
//	cittok [-config path] serve      start the web server (default)
//	cittok [-config path] init       create the data folder and set the admin passcode
//	cittok [-config path] passcode   change the admin passcode
//	cittok [-config path] backup     write a backup file (see -h on the command)
//	cittok [-config path] restore F  restore a backup file into the data folder
//	cittok loadtest -url URL         simulate a class of viewers against a server
//	cittok version                   print the version
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/CITDrum/CITtok/internal/admin"
	"github.com/CITDrum/CITtok/internal/backup"
	"github.com/CITDrum/CITtok/internal/config"
	"github.com/CITDrum/CITtok/internal/db"
	"github.com/CITDrum/CITtok/internal/httpapp"
	"github.com/CITDrum/CITtok/internal/loadtest"
	"github.com/CITDrum/CITtok/internal/video"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	configPath := flag.String("config", "/etc/cittok/cittok.toml", "path to the config file (optional)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: cittok [-config path] [serve|init|passcode|backup|restore|loadtest|version]\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	cmd := "serve"
	if flag.NArg() > 0 {
		cmd = flag.Arg(0)
	}
	if cmd == "version" {
		fmt.Println(version)
		return
	}
	if cmd == "loadtest" {
		if err := loadtest.Main(flag.Args()[1:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fatal(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	switch cmd {
	case "serve":
		err = serve(cfg, log)
	case "init":
		err = initCmd(cfg, false)
	case "passcode":
		err = initCmd(cfg, true)
	case "backup":
		err = backupCmd(cfg, flag.Args()[1:])
	case "restore":
		err = restoreCmd(cfg, flag.Args()[1:])
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "cittok:", err)
	os.Exit(1)
}

func serve(cfg config.Config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()

	worker := video.NewWorker(d, cfg.DataDir, cfg.FFmpeg, cfg.FFprobe, log)
	worker.AutoPublish = !cfg.RequireApproval
	if len(cfg.ScreenCommand) > 0 {
		worker.Screen = &video.Screener{Command: cfg.ScreenCommand, Frames: cfg.ScreenFrames, Timeout: cfg.ScreenTimeout.Duration}
		log.Info("automatic screening is on", "command", cfg.ScreenCommand[0])
	}
	go worker.Run(ctx)

	app, err := httpapp.New(cfg, d, worker, log)
	if err != nil {
		return err
	}
	app.Version = version
	app.BaseCtx = ctx
	go app.RunMaintenance(ctx)
	if ok, _ := app.Admin.HasPasscode(ctx); !ok {
		log.Warn("no admin passcode set; run `cittok init` to set one")
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Listen, "data_dir", cfg.DataDir, "version", version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

// initCmd creates the data folder and database, then sets the passcode.
// With change=false it refuses to overwrite an existing passcode.
func initCmd(cfg config.Config, change bool) error {
	ctx := context.Background()
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()

	store := &admin.Store{DB: d, TTL: cfg.SessionTTL.Duration}
	has, err := store.HasPasscode(ctx)
	if err != nil {
		return err
	}
	if has && !change {
		fmt.Println("Already initialised. Use `cittok passcode` to change the admin passcode.")
		return nil
	}
	if !has && change {
		fmt.Println("No passcode set yet; setting one now.")
	}

	pass, err := readPasscode()
	if err != nil {
		return err
	}
	if err := store.SetPasscode(ctx, pass); err != nil {
		return err
	}
	fmt.Printf("Admin passcode saved. Database: %s\n", cfg.DBPath())
	return nil
}

// readPasscode prompts twice without echo, or reads one line from a pipe.
// CITTOK_PASSCODE skips the prompt, for scripted installs.
func readPasscode() (string, error) {
	if v := os.Getenv("CITTOK_PASSCODE"); v != "" {
		return v, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read passcode: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprintf(os.Stderr, "New admin passcode (at least %d characters): ", admin.MinPasscodeLen)
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat passcode: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passcodes do not match")
	}
	return string(a), nil
}

// backupCmd writes one backup file. It is safe to run while the server is up.
func backupCmd(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	out := fs.String("out", cfg.BackupPath(), "folder to write the backup file to")
	keep := fs.Int("keep", cfg.BackupKeep, "how many backup files to keep in that folder (0 keeps all)")
	dbOnly := fs.Bool("db-only", false, "back up only the database (small and quick), not the videos")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: cittok [-config path] backup [-out folder] [-keep n] [-db-only]")
		fs.PrintDefaults()
	}
	fs.Parse(args)

	ctx := context.Background()
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()
	info, err := backup.Create(ctx, d, backup.Options{
		DataDir: cfg.DataDir, OutDir: *out, Keep: *keep, DatabaseOnly: *dbOnly, Version: version,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Backup written: %s (%d files, %.1f MB, took %s)\n",
		info.Path, info.Files, float64(info.Size)/1e6, info.Took)
	return nil
}

// restoreCmd unpacks a backup file into the data folder.
func restoreCmd(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	force := fs.Bool("force", false, "replace the existing database (it is kept as cittok.db.before-restore-<time>)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: cittok [-config path] restore [-force] cittok-backup-....tar")
		fmt.Fprintln(os.Stderr, "Stop CITtok before restoring.")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	n, err := backup.Restore(backup.RestoreOptions{Archive: fs.Arg(0), DataDir: cfg.DataDir, Force: *force})
	if err != nil {
		return err
	}
	// Opening the database checks it and applies any newer migrations.
	d, err := db.Open(context.Background(), cfg.DBPath())
	if err != nil {
		return fmt.Errorf("restored %d files, but the database will not open: %w", n, err)
	}
	d.Close()
	fmt.Printf("Restored %d files into %s. Start CITtok again.\n", n, cfg.DataDir)
	return nil
}
