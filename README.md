# Gallus-Commander

Dateimanager für das Terminal im Stil des Norton Commander, für Linux, in Go
geschrieben. Befehl: `gcom` (oder ausgeschrieben `gallus-commander`).

- Zwei Panels, klassische Funktionstasten, Menü, Maus optional
- Gespeicherte Verbindungen: SFTP, FTP, FTPS, SMB, WebDAV; Passwörter im Schlüsselbund oder in einer verschlüsselten Datei
- Archive (zip, tar, tar.gz/bz2/xz/zst, 7z, rar, iso, deb, rpm) wie Verzeichnisse öffnen; in zip und tar* auch ändern
- Dateisuche, Verzeichnisvergleich, Hotlist, Befehlszeile, Benutzermenü, Farbschemata
- DNS-Abfrage, Ping und Traceroute im Menü Werkzeuge
- Oberfläche in Deutsch, Englisch, Französisch und Italienisch
- Eine einzige statische Programmdatei ohne Abhängigkeiten (linux/amd64, arm64, armv7)

## Installation

Fertige Pakete und Archive: https://github.com/Gallus-Software/gallus-commander/releases

Debian, Ubuntu: `sudo apt install ./gallus-commander_<version>_linux_amd64.deb`

Fedora, openSUSE, RHEL: `sudo rpm -i gallus-commander_<version>_linux_amd64.rpm`

Aus dem Archiv: entpacken und `sudo ./install.sh` (oder `./install.sh ~/.local` nur für Sie).

Die Pakete legen `gcom` und `gallus-commander` unter `/usr/bin` an.

## Bedienung

F1 zeigt die Hilfe mit allen Tasten, F9 das Menü, F10 beendet.
Einstellungen: `~/.config/gallus-commander/`. Root-Zugriff über SFTP ohne Root-Anmeldung: `docs/root-zugriff.de.md`.

## Bauen

```
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o gcom ./cmd/gcom
go test ./...
```

Pakete und Archive: `goreleaser release --snapshot --clean`.

Lizenz: MIT (siehe `LICENSE`). Copyright EUL.CH GmbH. Entwickler: Reto Waldvogel.
