# Auf einen Linux-Server mit Root-Rechten zugreifen

Gallus-Commander verbindet sich über SFTP. Wie Sie dabei zu Root-Rechten kommen, hängt davon ab, ob sich der Server direkt als `root` anmelden lässt.

## Fall 1: Anmeldung als root ist erlaubt

Das ist der einfache Fall. In `F2` legen Sie eine Verbindung an:

| Feld | Wert |
|------|------|
| Protokoll | SFTP |
| Rechner (Name oder IP) | Adresse des Servers |
| Port | meist 22 |
| Benutzer | `root` |
| Anmeldung | Passwort oder SSH-Schlüssel |

Mehr ist nicht nötig. Aus Sicherheitsgründen sperren viele Server die Anmeldung als root (`PermitRootLogin no` oder `DenyUsers root` in `/etc/ssh/sshd_config`). Dann gilt Fall 2.

## Fall 2: Anmeldung nur als normaler Benutzer, Root-Rechte über sudo

Hier meldet sich Gallus-Commander als normaler Benutzer an und startet auf dem Server den SFTP-Dienst mit `sudo`. Das Panel zeigt danach das ganze Dateisystem mit Root-Rechten. Gallus-Commander kann dazu nie nach einem sudo-Passwort fragen, deshalb braucht es eine Regel auf dem Server, die genau diesen einen Befehl ohne Passwort erlaubt.

### Schritt 1: Den Pfad des SFTP-Dienstes finden

Auf dem Server:

```
grep -i sftp /etc/ssh/sshd_config
```

Die Zeile `Subsystem sftp ...` nennt den Pfad. Übliche Orte:

| Distribution | Pfad |
|--------------|------|
| Debian, Ubuntu, Raspberry Pi OS | `/usr/lib/openssh/sftp-server` |
| RHEL, Rocky, Alma, Fedora, openSUSE | `/usr/libexec/openssh/sftp-server` |
| Arch | `/usr/lib/ssh/sftp-server` |

Steht dort `internal-sftp`, gibt es keine eigene Datei. Dann suchen Sie sie mit `find / -name sftp-server 2>/dev/null`.

### Schritt 2: Die sudoers-Regel anlegen

Als Benutzer mit sudo-Recht, hier `rwa` (ersetzen Sie Benutzer und Pfad durch Ihre Werte):

```
echo 'rwa ALL=(root) NOPASSWD: /usr/lib/openssh/sftp-server' | sudo tee /etc/sudoers.d/gcom-sftp
sudo chmod 440 /etc/sudoers.d/gcom-sftp
sudo visudo -c
```

`visudo -c` muss für die neue Datei «parsed OK» melden. Eine fehlerhafte sudoers-Datei kann sudo blockieren, also immer prüfen.

Prüfen, dass kein Passwort mehr verlangt wird:

```
sudo -n /usr/lib/openssh/sftp-server -h
```

Es erscheint der Hilfetext. Meldet sudo «a password is required», passt die Regel nicht (falscher Benutzer oder Pfad).

### Schritt 3: Anmeldung per SSH-Schlüssel einrichten (empfohlen)

Auf dem Rechner, auf dem Gallus-Commander läuft:

```
ssh-keygen -t ed25519 -f ~/.ssh/gcom_server -N ''
ssh-copy-id -i ~/.ssh/gcom_server.pub -p 22 rwa@server
```

Ohne Schlüssel funktioniert auch das Passwort des Benutzers. Der Schlüssel ist aber sicherer und bequemer.

### Schritt 4: Verbindung in Gallus-Commander eintragen

`F2`, dann `Einfg` (neue Verbindung):

| Feld | Wert |
|------|------|
| Protokoll | SFTP |
| Rechner (Name oder IP) | Adresse des Servers |
| Port | Port von sshd |
| Benutzer | `rwa` (der normale Benutzer, nicht root) |
| Anmeldung | SSH-Schlüssel |
| Schlüsseldatei | `/home/ich/.ssh/gcom_server` (Pfad auf dem Rechner, auf dem Gallus-Commander läuft) |
| SFTP-Befehl | `sudo -n /usr/lib/openssh/sftp-server` |

Das Feld SFTP-Befehl ist der Kern. Bleibt es leer, arbeiten Sie nur mit den Rechten des Benutzers.

### Wenn etwas nicht klappt

| Meldung | Ursache |
|---------|---------|
| `unable to authenticate` | Benutzername falsch (Tippfehler, Leerzeichen), Schlüssel nicht eingetragen oder falsches Passwort |
| `sudo: a password is required` | Die sudoers-Regel fehlt oder passt nicht zu Benutzer und Pfad |
| `no such file or directory` zum Befehl | Der Pfad zu `sftp-server` stimmt nicht (Schritt 1) |
| `sudo: sorry, you must have a tty` | Ältere Systeme mit `Defaults requiretty`: in `visudo` die Zeile `Defaults:rwa !requiretty` ergänzen |
| `permission denied` im Panel | Der SFTP-Befehl ist leer oder die Verbindung wurde vor der Änderung geöffnet: trennen und neu verbinden |

Bei einem fehlgeschlagenen Befehl zeigt Gallus-Commander die Fehlermeldung des Servers mit an.

## Was nicht geht: `su -`

Mit `su -` wechselt man in eine interaktive Root-Sitzung und gibt das Root-Passwort ein. Das ist eine Eingabe auf einem Terminal, die Gallus-Commander nicht führen kann, denn SFTP kennt keine Passworteingabe mitten in der Sitzung. Wer nur `su` hat, richtet stattdessen sudo ein (Schritt 2), das ist ohnehin der übliche Weg.

## Sicherheitshinweis

Die Regel gibt dem Benutzer über den SFTP-Dienst Lese- und Schreibzugriff auf alle Dateien des Servers, also faktisch Root-Rechte. Sichern Sie deshalb den Schlüssel des Benutzers wie einen Root-Schlüssel:

- Der private Schlüssel gehört nur auf Rechner, denen Sie vertrauen.
- Eine Passphrase auf dem Schlüssel schützt bei Verlust des Rechners.
- Erlauben Sie in der sudoers-Regel nur diesen einen Befehl, nie `ALL`.
