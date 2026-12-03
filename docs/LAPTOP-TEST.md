# MiracleOS auf einem älteren Laptop testen

Die Installer-ISO ist für x86-64-PCs (amd64). Sie enthält neben NetworkManager
Firmware für verbreitete Intel-, Realtek-, Qualcomm/Atheros-, Broadcom- und
MediaTek-WLAN-Adapter. Der Linux-Kernel lädt passende Treiber automatisch; die
genaue Kompatibilität hängt vom verbauten Adapter ab. Manche älteren
Broadcom-Karten benötigen zusätzliche modellspezifische Treiber.

Für Audio enthält das Abbild ALSA mit UCM-Profilen, PipeWire/WirePlumber,
Intel-SOF-Firmware und **PulseAudio-Lautstärkeregler** (pavucontrol). Bei einem
erkannten Bluetooth-Adapter unter **Einstellungen → Bluetooth** einschalten,
suchen, koppeln und verbinden. **Bluetooth-Verwaltung** (Blueman) bleibt als
Reserve im Startmenü. PipeWire unterstützt damit auch Bluetooth-Audio.
Ein Laptop ohne Bluetooth-Hardware erhält dadurch keinen Bluetooth-Adapter.

## Prüfen, bevor Windows gelöscht wird

1. Daten sichern. Von der neuen ISO auf einem USB-Stick starten. Das
   Installationsfenster schließen und im Live-Desktop bleiben. Noch keine
   Festplatte im Installer zur Installation bestätigen.
2. Unter **Einstellungen → Netzwerk** ein WLAN auswählen und das Passwort
   eingeben. Die Netzliste ist direkt in den Einstellungen. Im Live-Test
   ist kein Root-Passwort vorgesehen; verwende nur das WLAN-Passwort. Nach
   der Verbindung im Browser eine Seite öffnen. Bei einem versteckten WLAN
   das Netz manuell hinzufügen.
3. Nach dem WLAN-Verbindungsaufbau **Einstellungen → Zeit & Sprache**
   öffnen. Dort muss das aktuelle Datum mit Zeitzone Europe/Berlin stehen.
   Falls gerade erst verbunden, einige Sekunden warten und **Erneut prüfen**.
   Der Status sollte einen aktiven NTP-Dienst und eine synchronisierte Systemuhr
   anzeigen. Ohne Internet kann ein falsches BIOS-Datum falsch bleiben; dann
   Datum im HP-BIOS prüfen und bei wiederholtem Rückfall die RTC-Batterie prüfen.
4. Lautsprecher und Kopfhörer testen, gegebenenfalls das passende Ausgabegerät
   im Lautstärkeregler auswählen. Falls Bluetooth vorhanden ist, ein Gerät
   koppeln und bei Kopfhörern die Wiedergabe prüfen.
5. Im nativen Explorer eine Audio-CD einlegen, Tracks anzeigen und exportieren.
   Den geöffneten Ordner prüfen, dann Dateien auf einen separaten USB-Stick
   kopieren, auswerfen und auf einem zweiten Gerät abspielen. Eine Daten-CD
   zusätzlich als getrennten Fall testen.
6. Unter **Einstellungen → Updates** ein verfügbares signiertes Update prüfen.
   Debian-Pakete und Firmware werden nicht über den MiracleOS-Release-Kanal
   installiert. Für die neu hinzugekommenen Systempakete beim ersten Test
   die neu gebaute ISO verwenden, nicht nur den Desktop einer alten ISO
   über GitHub aktualisieren.

Falls etwas nicht erkannt wird, helfen das HP-Systemmodell und unter Linux die
Ausgaben von `lspci -nnk`, `lsusb`, `rfkill list` und `aplay -l`. Bei
Bluetooth zusätzlich `bluetoothctl list`. Keine WLAN-Passwörter oder
Seriennummern in einen öffentlichen Fehlerbericht kopieren.

## Reine USB-Testversion auf dem Mac schreiben

Der Repository-Workflow **MiracleOS USB-Test-ISO** erzeugt auf den Zweigen
`laptop-usb-test`, `laptop-usb-bluetooth` und `laptop-usb-date` ein herunterladbares Testabbild mit Prüfsumme und
`Flash-MiracleOS-macOS.command`. Entpacke das ZIP vollständig. Die ISO als
Datei auf einen leeren Stick zu ziehen macht den Stick nicht bootfähig.
Starte im entpackten Ordner stattdessen `bash ./Flash-MiracleOS-macOS.command`.
Das Skript prüft die ISO und bietet nur einen externen physischen USB-Datenträger
als Ziel an; es schreibt erst nach manueller Auswahl und Bestätigung. Dabei
werden alle bisherigen Daten auf dem gewählten Stick gelöscht.

Am HP direkt nach dem Einschalten **Esc**, dann **F9** drücken und den
USB-Stick wählen. Die Testversion startet ohne Installer und sperrt Installation
und Reset. Windows bleibt auf der internen Platte; die Live-Sitzung speichert
keine Einstellungen über einen Neustart. Exportierte Musik kannst du auf
einen separaten Datenträger kopieren, bevor du ausschaltest.

Für einen lokalen Test-Build in einer separaten Debian-13-Build-VM gilt:
`sudo env MIRACLEOS_LIVE_ONLY=1 bash scripts/iso/build.sh /pfad/zum/build /pfad/zu/luna-browser`.
Der normale ISO-Build ohne diese Option enthält weiterhin den Installer.

Vor der Freigabe zusätzlich das Abbild in einer virtuellen Maschine als
USB-Massenspeicher mit Legacy-BIOS und 4 GB RAM starten, nicht als CD-ROM.
Prüfen, dass der Desktop ohne Installer startet und eine leere zweite virtuelle
Festplatte während des Tests unverändert bleibt. Der CI-Boot-Report prüft
die Abbildstruktur, ersetzt aber keinen Starttest.
