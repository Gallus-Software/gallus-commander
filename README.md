# Gallus-Commander

Dateimanager für das Terminal im Stil des Norton Commander, für Linux, in Go
geschrieben, und eine Alternative zum Midnight Commander. Befehl: `gcom` (oder
ausgeschrieben `gallus-commander`).

*English: a dual-panel terminal file manager for Linux and an alternative to
Midnight Commander, with saved connections (SFTP, FTP, FTPS, SMB, WebDAV),
archives as directories, file search, directory compare and network tools.
Single static binary. Install with apt (see below) or from the releases page.*

- Zwei Panels, klassische Funktionstasten, Menü, Maus optional
- Gespeicherte Verbindungen: SFTP, FTP, FTPS, SMB, WebDAV; Passwörter im Schlüsselbund oder in einer verschlüsselten Datei
- Archive (zip, tar, tar.gz/bz2/xz/zst, 7z, rar, iso, deb, rpm) wie Verzeichnisse öffnen; in zip und tar* auch ändern
- Dateisuche, Verzeichnisvergleich, Hotlist, Befehlszeile, Benutzermenü, Farbschemata
- DNS-Abfrage, Ping und Traceroute im Menü Werkzeuge
- Oberfläche in Deutsch, Englisch, Französisch und Italienisch
- Eine einzige statische Programmdatei ohne Abhängigkeiten (linux/amd64, arm64, armv7)

## Installation

Fertige Pakete und Archive: https://github.com/Gallus-Software/gallus-commander/releases

Debian, Ubuntu, Raspberry Pi OS (amd64, arm64, armhf) über das apt-Repository, mit Updates durch `apt upgrade`:

```sh
curl -fsSL https://gallus-software.github.io/apt/setup.sh | sudo sh
sudo apt install gallus-commander
```

Ohne `curl`, nur mit `wget`: `wget -q -O - https://gallus-software.github.io/apt/setup.sh | sudo sh`

Das Skript `setup.sh` legt nur Schlüssel und Paketquelle an; es installiert nichts. Wer es lieber von Hand macht:

```sh
sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSL https://gallus-software.github.io/apt/gallus-software.asc -o /etc/apt/keyrings/gallus-software.asc
echo "deb [signed-by=/etc/apt/keyrings/gallus-software.asc] https://gallus-software.github.io/apt stable main" | sudo tee /etc/apt/sources.list.d/gallus-software.list
sudo apt update
sudo apt install gallus-commander
```

Schlüssel-Fingerabdruck: `6397 0BF0 1794 6C45 DAA1 88AD 4877 38E5 8007 AA3C`

Oder einzelne Datei: `sudo apt install ./gallus-commander_<version>_linux_amd64.deb`

Fedora, RHEL, AlmaLinux, Rocky Linux, openSUSE (x86_64, aarch64, armv7hl) über das rpm-Repository, mit Updates durch `dnf upgrade`:

```sh
curl -fsSL https://gallus-software.github.io/rpm/setup.sh | sudo sh
sudo dnf install gallus-commander
```

Ohne `curl`: `wget -q -O - https://gallus-software.github.io/rpm/setup.sh | sudo sh`. Auf openSUSE heisst der zweite Befehl `sudo zypper install gallus-commander`. Die Metadaten des Repositories sind signiert (`repo_gpgcheck`), derselbe Schlüssel wie bei apt.

Oder einzelne Datei: `sudo rpm -i gallus-commander_<version>_linux_amd64.rpm`

Aus dem Archiv: entpacken und `sudo ./install.sh` (oder `./install.sh ~/.local` nur für Sie).

Die Pakete legen `gcom` und `gallus-commander` unter `/usr/bin` an.

## Community

Für alle Gallus-Programme gibt es einen gemeinsamen Discord-Server «Gallus-Freeware»: https://discord.gg/HbPzfcP6Xh

Dort können Sie Fragen stellen, Fehler melden und Ideen einbringen. Gallus-Commander hat ein eigenes Forum mit den Stichwörtern Frage, Fehler, Idee und Erledigt. Im Programm steht die Adresse im Menü Hilfe («Community (Discord)») und im Dialog «Über». Das Programm öffnet sie nie von selbst und greift nicht auf Discord zu.

*English: all Gallus programs share one Discord server, "Gallus-Freeware" (https://discord.gg/HbPzfcP6Xh). Ask questions, report bugs and share ideas there; Gallus-Commander has its own forum.*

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
