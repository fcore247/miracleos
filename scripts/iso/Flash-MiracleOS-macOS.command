#!/bin/bash
# Runs only on the user's Mac, with a manually selected external USB disk.
set -euo pipefail

if [[ $(uname -s) != Darwin ]]; then
  echo 'Dieses Skript ist nur für macOS.' >&2
  exit 1
fi

cd -- "$(dirname -- "$0")"
image=MiracleOS-USB-Test-amd64.iso
if [[ ! -f $image || ! -f SHA256SUMS ]]; then
  echo "Lege $image, SHA256SUMS und dieses Skript zusammen in einen Ordner." >&2
  exit 1
fi
echo 'Prüfe die ISO …'
expected=$(awk -v name="$image" '$2 == name {print $1}' SHA256SUMS)
[[ $expected =~ ^[0-9a-f]{64}$ ]] || { echo 'Keine gültige ISO-Prüfsumme.' >&2; exit 1; }
actual=$(shasum -a 256 "$image" | awk '{print $1}')
[[ $actual == "$expected" ]] || { echo 'Prüfsumme falsch. Nichts geschrieben.' >&2; exit 1; }

external_disks() {
  LC_ALL=C diskutil list external physical
}
external_disks
printf '\nWelcher USB-Stick darf gelöscht werden? Kennung diskN eingeben: '
read -r disk
[[ $disk =~ ^disk[0-9]+$ ]] || { echo 'Keine gültige Festplattenkennung.' >&2; exit 1; }
verify_disk() {
  external_disks | awk -v dev="/dev/$disk" '$1 == dev {found=1} END {exit !found}' || return 1
  local plist="$1"
  diskutil info -plist "/dev/$disk" > "$plist" || return 1
  local whole_disk
  whole_disk=$(/usr/libexec/PlistBuddy -c 'Print :WholeDisk' "$plist" 2>/dev/null) ||
    whole_disk=$(/usr/libexec/PlistBuddy -c 'Print :Whole' "$plist" 2>/dev/null) || return 1
  [[ $whole_disk == true ]] || return 1
  [[ $(/usr/libexec/PlistBuddy -c 'Print :Internal' "$plist") == false ]] || return 1
  [[ $(/usr/libexec/PlistBuddy -c 'Print :BusProtocol' "$plist") == USB ]] || return 1
  [[ $(/usr/libexec/PlistBuddy -c 'Print :TotalSize' "$plist") -ge $(stat -f %z "$image") ]] || return 1
}
plist=$(mktemp)
trap 'rm -f -- "$plist"' EXIT
verify_disk "$plist" || { echo 'Kein geeigneter externer USB-Datenträger. Nichts geschrieben.' >&2; exit 1; }
diskutil info "/dev/$disk"
printf '\nAlle Daten auf /dev/%s werden gelöscht. Zum Bestätigen exakt FLASH %s eingeben: ' "$disk" "$disk"
read -r confirmation
[[ $confirmation == "FLASH $disk" ]] || { echo 'Abgebrochen. Nichts geschrieben.'; exit 0; }

# Authenticate before the final device check. Never proceed after sudo failure.
sudo -v
original=$(shasum -a 256 "$plist" | awk '{print $1}')
if ! verify_disk "$plist" || [[ $(shasum -a 256 "$plist" | awk '{print $1}') != "$original" ]]; then
  echo 'Der USB-Datenträger hat sich geändert. Nichts geschrieben.' >&2
  exit 1
fi
diskutil unmountDisk "/dev/$disk"
sudo dd if="$image" of="/dev/r$disk" bs=4m
sync
diskutil eject "/dev/$disk"
echo 'USB-Stick fertig. Den HP damit starten (beim Einschalten Esc, dann F9).'
