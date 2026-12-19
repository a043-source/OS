# OldPC2Cloud

OldPC2Cloud macht aus einem alten PC einen kleinen Heimserver. Der PC startet
direkt in eine Text-Oberfläche. Es gibt keinen Desktop und keine Anmeldung.

Das Projekt ist ein Prototyp.

## Was es kann

- Einrichtung beim ersten Start: Sprache, Tastatur, Netzwerk, Server-Name und
  Benutzerkonto.
- Übersicht über CPU, Speicher, Festplatten, Netzwerk und Laufzeit.
- LAN und WLAN einrichten und die Internetverbindung prüfen.
- Einstellungen für Design, Ton, Sprache und System.
- App Store: Module aus GitHub-Releases installieren und aktualisieren.
- Module verwalten, neu starten und herunterfahren.

Automatische System-Updates sind noch nicht fertig.

## Voraussetzungen

- Go 1.24.2 oder neuer
- Linux für echte Systemänderungen (Hostname, Netzwerk, Benutzerkonto, Neustart)
- Für die ISO: ein Debian- oder Ubuntu-Rechner mit Root-Rechten oder GitHub
  Actions

## Projekt starten

```sh
go build ./...
go test ./...
go vet ./...
go build -ldflags "-X main.version=0.1.0" -o oldpc2cloud ./cmd/oldpc2cloud
./oldpc2cloud --version
```

`./oldpc2cloud` ohne weitere Angaben startet die Konsole direkt auf dem Rechner.
Es braucht Root-Rechte und ändert echte Systemeinstellungen.

### Sicher ausprobieren

Mit `--root` werden Einstellungen und Fortschritt in einen eigenen Ordner
geschrieben. Echte Systembefehle sind dann gesperrt.

```sh
mkdir -p /tmp/oldpc-preview/root/etc/oldpc2cloud /tmp/oldpc-preview/root/var/lib/oldpc2cloud
cp configs/settings.example.json /tmp/oldpc-preview/root/etc/oldpc2cloud/settings.json
./oldpc2cloud --root /tmp/oldpc-preview/root
```

Der Einrichtungsassistent startet, solange die Einrichtung nicht abgeschlossen
ist. Der letzte Schritt braucht echte Rechte und klappt in der Vorschau nicht.
Strg+C beendet die Vorschau.

## ISO bauen

Die ISO wird am einfachsten über GitHub Actions gebaut:

1. Projekt auf GitHub hochladen.
2. Auf GitHub **Actions** öffnen, **Build ISO** wählen und **Run workflow**
   klicken. Der Bau dauert 15 bis 30 Minuten.
3. Nach dem Lauf das Artifact **oldpc2cloud-iso** herunterladen. Es enthält
   `oldpc2cloud.iso`.

Auf einem Debian- oder Ubuntu-Rechner geht es auch direkt:

```sh
sudo ./build-iso.sh --install-deps
```

Mehr zum Bauen steht in `build/README.md`.

## USB-Stick erstellen

1. Rufus (<https://rufus.ie>) öffnen.
2. `oldpc2cloud.iso` und den USB-Stick auswählen.
3. Unter **Persistent partition size** einen Wert größer 0 eintragen, zum
   Beispiel 8192 MB.
4. Start klicken und im Dialog **ISO Image mode** wählen.

Rufus legt eine Persistenz-Partition an. Einstellungen, Einrichtung und
Benutzerkonto bleiben dann nach einem Neustart erhalten.

Den PC vom USB-Stick starten. Es erscheint kein Bootmenü. Nach kurzer Zeit lädt
die Konsole und die Einrichtung startet.
