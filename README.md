# OldPC2Cloud

OldPC2Cloud macht aus einem alten PC ein funktionierendes Homelab. Der PC bootet
direkt in eine Text-Oberfläche. Es gibt keine GUI.

## Was es kann

  - Einrichtung beim ersten Start: Sprache, Tastatur, Netzwerk, Server-Name und
    Benutzerkonto.
  - Echtzeit Übersicht über CPU, Speicher, Festplatten, Netzwerk und Laufzeit.
  - LAN und WLAN einrichten und aus den GitHub-Releases laden,
    installieren und den PC neu starten.
  - Module verwalten, neu starten und herunterfahren.
  - Einstellungen für Design, Ton, Sprache und System.
  - App Store: Module aus GitHub-Releases installieren und aktualisieren.
  - App Store: lokale Dateien und USB-Sticks nach ISO-Abbildern durchsuchen und
    als Modul (virtuelle Maschine) installieren.
  - System-Updates: die neueste ISO

## ISO-Module (virtuelle Maschinen)

Normale ISO-Abbilder wie **Home Assistant OS** laufen als Modul in einer
virtuellen Maschine.

  1. ISO herunterladen und auf einen USB-Stick kopieren, zum Beispiel in den
     Hauptordner.
  2. USB-Stick einstecken. OldPC2Cloud hängt den Stick automatisch nur lesend
     ein und öffnet den Dateimanager. Alternativ: **App Store** öffnen und
     **L** drücken. ISO-Dateien ohne USB-Stick in den Ordner
     `/var/lib/oldpc2cloud/import` legen; er erscheint als **Lokale Dateien**.
  3. Ordner und ISO auswählen (Dateien werden gesucht und in Unterordnern
     gefunden).
  4. Modulnamen eingeben, zum Beispiel `HomeAssistant`. Die ID wird
     `homeassistant`.
  5. OldPC2Cloud kopiert die ISO ins Modul, legt das Modul an und zeigt die
     normale Modulseite mit Start, Stopp, Neustart, Logs, Konfiguration und
     Deinstallieren.
  6. **Start service** startet die VM. Danach öffnet **View (VM-Konsole)** die
textkonsole der VM. **Strg+]** beendet die Konsole und führt zurück zur
Oberfläche.

Das **Home Assistant Installer-ISO** (`hai-live-haos-*.iso`, die normale
Home-Assistant-OS-ISO) enthält das fertige HAOS-Festplatten-Abbild. Beim
Anlegen des Moduls schreibt OldPC2Cloud dieses Abbild automatisch auf die
virtuelle Festplatte; der Text-Installer des ISO wäre in der Text-Oberfläche
nicht bedienbar. **Start service** bootet die VM dann direkt in Home Assistant
OS. Der erste Start dauert einige Minuten, bis Home Assistant im Browser
erreichbar ist. Die Modulseite zeigt vor dem Start ISO, RAM, CPUs, Festplatte,
Netzwerk und Web-Oberfläche an.

**View (VM-Konsole)** öffnet die serielle Textkonsole der VM. **Strg+]** beendet
die Konsole und führt zurück zur Oberfläche. Home Assistant OS zeigt dort
Bootmeldungen und dann `haos login:`. Als `root` anmelden (kein Passwort) und
`ha` eingeben für die Home-Assistant-CLI. Eingerichtet wird Home Assistant im
Browser unter der angezeigten Web-Adresse (Standard: Port `8123`).

Andere ISOs starten als CD-ROM von der ISO. Auf der seriellen Konsole sind sie
nur bedienbar, wenn ihr Installer eine Textkonsole auf `ttyS0` anbietet.
Installer, die ausschließlich eine grafische Oberfläche auf dem Bildschirm
nutzen, können in der Text-Oberfläche nicht bedient werden.

### Netzwerk

Die VM wird beim Start automatisch versorgt:

  - **LAN:** Ist ein Ethernet-Kabel angeschlossen und hat der Anschluss eine
    Verbindung, läuft die VM gebrückt über die Netzwerkkarte (`macvtap`). Sie
    bekommt eine eigene IP vom Router und ist wie andere Geräte im Netz
    erreichbar (mDNS, Broadcast, eigene Ports).
  - **WLAN:** Sonst nutzt die VM NAT über den Host. Sie ist über die IP des
    Servers erreichbar. Die Ports `8123` (Web-Oberfläche) und weitere Ports
    aus der Konfiguration werden vom Host auf die VM weitergeleitet.

Die VM hat eine feste MAC-Adresse, damit der Router ihr immer dieselbe IP gibt.
Die Einstellungen stehen pro Modul in
`/var/lib/oldpc2cloud/modules/<id>/config.json`:

```json
{
  "memory_mb": 2048,
  "cpus": 2,
  "disk_gb": 16,
  "host_forwards": [8123]
}
```

Änderungen gelten nach **Stop service** und **Start service**. Die VM-Festplatte
(`disk.qcow2` im Modulordner) bleibt erhalten. Die installierte ISO-Kopie liegt
im Modulordner unter `image/`; der USB-Stick kann nach der Installation
abgezogen werden.

## Updates

Im Menü **Aktualisierungen** prüft OldPC2Cloud die GitHub-Releases von
`a043-source/OS` und lädt die neueste `oldpc2cloud.iso` herunter. Die Datei
wird über die SHA-256-Prüfsumme aus dem Release geprüft.

  - **Vom USB-Stick gestartet:** OldPC2Cloud wird auf die interne Festplatte
    installiert (GPT mit BIOS-Boot-Partition, EFI-Partition, Slot A und
    Datenpartition, GRUB für BIOS und UEFI). Danach zeigt der Bildschirm: Zieh
    den USB-Stick ab und drücke Enter. Erst dann startet der PC neu und lädt
    von der internen Festplatte. Alle Daten auf der internen Festplatte werden
    dabei gelöscht. Gespeicherte Einstellungen und Daten vom USB-Stick werden
    übernommen.
  - **Von der internen Festplatte gestartet:** Das Update kommt in den freien
    Slot (A/B). Beim Neustart lädt GRUB die neue Version. Erreicht sie die
    Oberfläche nicht, nimmt GRUB beim nächsten Start automatisch wieder den
    alten Slot.
  - Unter **Einstellungen → Aktualisierungen** kannst du automatische Updates
    abschalten und das GitHub-Repository ändern. Mit ausgeschalteten
    automatischen Updates startet Enter im Update-Menü den ganzen Ablauf.

## Benutzerverwaltung

Im Menü **Benutzerverwaltung** legst du Benutzer an, setzt Passwörter und
bestimmst pro Benutzer, welche installierten Module er nutzen darf.

  - Der Administrator aus der Ersteinrichtung steht automatisch in der Liste:
    Rolle `admin`, `modules: ["*"]` (alle Module). Er kann nicht gelöscht und
    nicht eingeschränkt werden.
  - Neue Benutzer sind normale Benutzer (`user`) und starten ohne Modulzugriff.
    Die erlaubten Module werden einzeln ein- und ausgeschaltet.
  - Passwörter werden nur als bcrypt-Hash gespeichert, nie im Klartext.

### Gemeinsame Liste für Module

Alle Module lesen dieselbe Datei:

`/var/lib/oldpc2cloud/users.json` (Dateimodus 0600, Eigentümer root)

Aufbau (Schema-Version 1):

```json
{
  "version": 1,
  "admin_username": "alice",
  "users": [
    {
      "username": "alice",
      "role": "admin",
      "password_hash": "$2a$10$...",
      "modules": ["*"],
      "created_at": "2026-12-21T12:00:00Z",
      "updated_at": "2026-12-21T12:00:00Z"
    },
    {
      "username": "bob",
      "role": "user",
      "password_hash": "$2a$10$...",
      "modules": ["file-cloud"],
      "created_at": "2026-12-21T12:00:00Z",
      "updated_at": "2026-12-21T12:00:00Z"
    }
  ]
}
```

So melden Module Benutzer an:

  - Benutzer und Passwort aus dem Anmeldeformular des Moduls gegen
    `password_hash` prüfen (bcrypt, zum Beispiel
    `golang.org/x/crypto/bcrypt`). Leere Hashes oder unbekannte Benutzer werden
    abgelehnt.
  - Zugriff auf das Modul mit der ID `<id>`: `role == "admin"` oder `modules`
    enthält `"*"` oder `<id>`. Eine leere Liste bedeutet: kein Modulzugriff.
  - Die Datei bei jeder Anmeldung neu lesen. Änderungen in der
    Benutzerverwaltung gelten dann sofort.
  - Module laufen als root (systemd-Einheit) und können die Datei deshalb lesen.
  - Das Format ändert sich nur mit einer neuen `version`.

## Admin-App-API

OldPC2Cloud stellt für die Expo-App **OldPC2Cloud Admin** eine lokale API auf
TCP-Port `8790` bereit. UDP auf demselben Port beantwortet den
Broadcast-Request `OLDPC2CLOUD_DISCOVER_V1`; die Antwort enthält Servername,
Hostname, Port, Softwareversion und API-Version. Dadurch kann die App den
Server ohne vorher bekannte IP-Adresse finden.

Die HTTP-Antworten sind JSON und enthalten bei Fehlern `error` und einen
deutschen `message`-Text. `GET /api/v1/info` ist öffentlich und liefert die
API-Version zur Kompatibilitätsprüfung. Die geschützten Endpunkte sind:

  - `POST /api/v1/login` mit `{"username":"…","password":"…"}`. Nur ein
    Administrator aus `/var/lib/oldpc2cloud/users.json` wird akzeptiert. Die
    Antwort enthält ein zufälliges Bearer-Token; Passwörter und Passwort-Hashes
    werden nie über die API ausgegeben. Fehlversuche werden begrenzt.
  - `GET /api/v1/settings` liefert die validierte Konfiguration und
    `applied_at`.
  - `PATCH /api/v1/settings` nimmt nur die geänderten Einstellungsfelder an.
    Verschachtelte Objekte werden zusammengeführt. Unbekannte Felder,
    ungültige Zeitzonen, ungültige Ports und eine Änderung, die alle aktivierten
    Netzwerkschnittstellen abschalten würde, werden abgelehnt. Nach dem
    atomaren Speichern wird die Datei erneut geladen; die Antwort enthält die
    tatsächlich gespeicherten Werte, `applied_at`, `restart_required` und
    mögliche Anwendungsfehler.
  - `POST /api/v1/restart` benötigt `{"confirmed":true}`. Ohne ausdrückliche
    Bestätigung wird der Neustart abgelehnt.

Bearer-Tokens werden nur im Arbeitsspeicher gehalten und laufen nach 30 Minuten
ohne erfolgreiche authentifizierte Aktion ab. Die App speichert ausschließlich
das Token mit SecureStore und verwirft das eingegebene Passwort nach der
Anmeldung.

**Sicherheit:** Die API ist für ein vertrauenswürdiges lokales Netzwerk
vorgesehen. HTTP verschlüsselt die Verbindung nicht; veröffentliche Port 8790
nicht im Internet und verwende die App nicht in einem untrusted WLAN. Die API
startet zusammen mit dem OldPC2Cloud-Prozess und wird in `--root`-Vorschauen
nicht geöffnet.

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
     klicken. Der Bau dauert 15 bis 30 Minuten. Der Ablaufplan zeigt jede Phase
     als eigene Karte (App bauen, Konfiguration vorbereiten, Debian-Basis laden,
     Live-System bauen, ISO erzeugen und prüfen, Release veröffentlichen). Ein
     Klick auf eine Karte zeigt die Schritte und das Log dieser Phase.
  3. Nach dem Lauf das Artifact **oldpc2cloud-iso** herunterladen. Es enthält
     `oldpc2cloud.iso` und die Prüfsumme `oldpc2cloud.iso.sha256`.

Auf einem Debian- oder Ubuntu-Rechner geht es auch direkt:

```sh
sudo ./build-iso.sh --install-deps
```

Mehr zum Bauen steht in `build/README.md`.

## USB-Stick erstellen

  1. Rufus (<https://rufus.ie>) öffnen.
  2. `oldpc2cloud.iso` und den USB-Stick auswählen.
  3. Unter **Persistent partition size** einen Wert größer 0 eintragen, zum
     Beispiel 8GB.
  4. Start klicken und im Dialog **ISO Image mode** wählen.
  5. Bestätigen "Alle Daten werden gelöscht"

Rufus legt eine Persistenz-Partition an. Einstellungen, Einrichtung und
Benutzerkonto bleiben dann nach einem Neustart erhalten.

Den PC vom USB-Stick starten. Es erscheint kein Bootmenü. Nach kurzer Zeit lädt
die Konsole und die Einrichtung startet.

Zum dauerhaften Installieren auf der internen Festplatte im Menü
**Aktualisierungen** öffnen. Der PC lädt die neueste ISO und installiert sie
auf die interne Festplatte. Zieh dann den USB-Stick ab und drücke Enter: Der
PC startet neu und startet danach ohne USB-Stick von der internen Festplatte.
