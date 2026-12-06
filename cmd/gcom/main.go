// Command gcom (also installed as gallus-commander) starts Gallus-Commander, a
// dual-panel terminal file manager.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"guisan/internal/config"
	"guisan/internal/connections"
	"guisan/internal/hotlist"
	"guisan/internal/i18n"
	"guisan/internal/ui"
	"guisan/internal/vfs"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.8.5"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	lang := flag.String("lang", "", "interface language (de, en, fr or it); overrides the settings for this run")
	flag.Parse()

	// The program was called guisan before; take its configuration along.
	if _, err := config.MigrateLegacyDir(); err != nil {
		return fmt.Errorf("move the old configuration: %w", err)
	}
	settingsPath, err := config.Path()
	if err != nil {
		return fmt.Errorf("locate settings: %w", err)
	}
	// A damaged settings file is not fatal: defaults apply and the user is told.
	settings, settingsErr := config.Load(settingsPath)

	code := *lang
	if code == "" {
		code = i18n.Resolve(settings.Language, os.Getenv)
	}
	tr, err := i18n.New(code)
	if err != nil {
		return fmt.Errorf("load translations: %w", err)
	}

	local := vfs.NewLocal()
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("determine working directory: %w", err)
	}
	home, err := local.Home()
	if err != nil {
		home = cwd
	}
	configDir, err := config.Dir()
	if err != nil {
		return fmt.Errorf("locate config directory: %w", err)
	}
	connPath := filepath.Join(configDir, "connections.toml")
	conns, connErr := connections.Load(connPath)
	var startup []string
	if connErr != nil {
		// Keep the damaged file instead of overwriting it with the next save.
		aside := connPath + ".damaged"
		if err := os.Rename(connPath, aside); err != nil {
			return fmt.Errorf("set aside damaged connections file: %w (original problem: %v)", err, connErr)
		}
		conns, _ = connections.Load(connPath)
		startup = append(startup, tr.T("connections.loaderror", connErr.Error(), aside))
	}
	hotPath := filepath.Join(configDir, "hotlist.toml")
	hot, hotErr := hotlist.Load(hotPath)
	if hotErr != nil {
		aside := hotPath + ".damaged"
		if err := os.Rename(hotPath, aside); err != nil {
			return fmt.Errorf("set aside damaged hotlist file: %w (original problem: %v)", err, hotErr)
		}
		hot, _ = hotlist.Load(hotPath)
		startup = append(startup, tr.T("hotlist.loaderror", hotErr.Error(), aside))
	}
	keepKeypadNumeric()
	return ui.Run(tr, local, ui.Options{
		Connections:     conns,
		Hotlist:         hot,
		CustomDir:       configDir,
		SecretsPath:     filepath.Join(configDir, "secrets.enc"),
		StartupMessages: startup,
		Version:         version,
		KnownHostsPath:  filepath.Join(configDir, "known_hosts"),
		StartDirs:       [2]string{cwd, home},
		Settings:        settings,
		SettingsPath:    settingsPath,
		SettingsErr:     settingsErr,
	})
}
