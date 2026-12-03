#!/usr/bin/env python3
"""Exercise the shipped installer inside an offline VM with a disposable disk."""
import base64
import pathlib
import subprocess
import sys
import tempfile

import pexpect

SERIAL_ARGS = (
    "console=ttyS0 systemd.debug_shell=ttyS0 "
    "systemd.mask=serial-getty@ttyS0.service"
)
HELPER = "/usr/local/lib/miracleos/system-helper.py"


def run(qemu_args, checks):
    accel = "kvm:tcg" if pathlib.Path("/dev/kvm").exists() else "tcg"
    vm = pexpect.spawn("qemu-system-x86_64", [
        "-machine", f"pc,accel={accel}", "-cpu", "max", "-smp", "2",
        "-m", "4096", "-display", "none", "-serial", "stdio", "-monitor", "none",
        "-nic", "none", "-no-reboot", *qemu_args,
    ], encoding="utf-8", codec_errors="replace", timeout=360)
    vm.logfile_read = sys.stdout
    try:
        # The debug shell is enabled only on the VM's local serial port, not in
        # the distributed ISO. Wait for the shell, not a serial login prompt.
        vm.expect(r"(?:root@[^\r\n#]+|bash-[0-9.]+)# ?")
        vm.sendline("stty -echo")
        for index, cmd in enumerate(checks, 1):
            print(f"VM check {index}/{len(checks)}", flush=True)
            # Base64 keeps arbitrary shell quoting out of the serial protocol.
            payload = base64.b64encode(cmd.encode()).decode()
            vm.sendline(f"printf %s {payload} | base64 -d | bash -e; printf '\\n__MIRACLE_STATUS_%s__\\n' \"$?\"")
            vm.expect(r"\r*\n__MIRACLE_STATUS_(\d+)__\r*\n", timeout=1800 if "confirmation" in cmd and "ERASE" in cmd else 360)
            if int(vm.match[1]):
                raise RuntimeError(f"VM assertion failed: {cmd}")
        vm.sendline("sync; systemctl poweroff")
        vm.expect(pexpect.EOF, timeout=100)
        vm.close()
        if vm.exitstatus != 0:
            raise RuntimeError("The VM did not shut down cleanly")
    finally:
        if vm.isalive():
            vm.terminate(force=True)


def main():
    iso = pathlib.Path(sys.argv[1]).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="miracle-installer-") as work:
        disk = pathlib.Path(work, "test.qcow2")
        kernel = pathlib.Path(work, "vmlinuz")
        initrd = pathlib.Path(work, "initrd.img")
        subprocess.run(["qemu-img", "create", "-f", "qcow2", disk, "20G"], check=True)
        subprocess.run(["xorriso", "-osirrox", "on", "-indev", iso,
                        "-extract", "/live/vmlinuz", kernel,
                        "-extract", "/live/initrd.img", initrd], check=True)
        writable_drive = ["-drive", f"if=virtio,file={disk},format=qcow2"]
        run([*writable_drive, "-device", "qemu-xhci", "-drive",
             f"if=none,id=live,file={iso},format=raw,readonly=on",
             "-device", "usb-storage,drive=live,removable=on", "-kernel", str(kernel),
             "-initrd", str(initrd), "-append",
             "boot=live components username=miracle live-config.timezone=Europe/Berlin "
             f"live-config.nocomponents=sudo noeject {SERIAL_ARGS}"], [
            "systemctl start live-config.service",
            "test -f /run/live/medium/live/filesystem.squashfs",
            "test -f /usr/share/applications/miracleos-install-system.desktop",
            "test ! -e /etc/miracleos/live-test-only",
            "test ! -e /etc/sudoers.d/live",
            "test \"$(readlink -f /etc/localtime)\" = /usr/share/zoneinfo/Europe/Berlin",
            "if runuser -u miracle -- sudo -n /usr/bin/true; then exit 1; fi",
            f"""printf null | runuser -u miracle -- sudo -n {HELPER} disks |
                python3 -c 'import json,sys; assert [d["path"] for d in json.load(sys.stdin)] == ["/dev/vda"]'""",
            f"""if printf '%s' '{{"disk":"/dev/vda"}}' | runuser -u miracle -- sudo -n {HELPER} install; then exit 1; fi; test ! -b /dev/vda1""",
            f"""touch /var/log/miracleos-install.log
                tail -n +1 -F /var/log/miracleos-install.log & tailer=$!
                trap 'kill "$tailer" 2>/dev/null || true' EXIT
                printf '%s' '{{"disk":"/dev/vda","confirmation":"ERASE"}}' |
                runuser -u miracle -- sudo -n {HELPER} install""",
            # Instrument only the disposable disk for serial observation.
            f"""mkdir -p /mnt/check
mount /dev/vda3 /mnt/check
test -f /mnt/check/var/lib/miracleos/setup-pending
test ! -f /mnt/check/usr/share/applications/miracleos-install-system.desktop
test ! -f /mnt/check/etc/polkit-1/rules.d/49-miracleos-live-wifi.rules
mount /dev/vda2 /mnt/check/boot/efi
test -f /mnt/check/boot/efi/EFI/BOOT/BOOTX64.EFI
umount /mnt/check/boot/efi
sed -i -E '/^[[:space:]]*linux[[:space:]]/ s|$| {SERIAL_ARGS}|' /mnt/check/boot/grub/grub.cfg
grep -Fq '{SERIAL_ARGS}' /mnt/check/boot/grub/grub.cfg
umount /mnt/check""",
        ])
        # Actual legacy BIOS/GRUB boot from disk, with no ISO or -kernel.
        run(writable_drive, [
            "test \"$(findmnt -no SOURCE /)\" = /dev/vda3",
            "test ! -e /run/live/medium/live/filesystem.squashfs",
            "systemctl is-enabled --quiet systemd-timesyncd && systemctl is-enabled --quiet NetworkManager && systemctl is-enabled --quiet greetd",
            f"""printf '%s' '{{"name":"Install Smoke","password":"ci-only-test-password"}}' |
                runuser -u miracle -- sudo -n {HELPER} setup""",
            "test ! -e /var/lib/miracleos/setup-pending",
            "id installsmoke; test -d /home/installsmoke; grep -q '^installsmoke:' /etc/passwd",
        ])
        print("Installer, BIOS disk boot, EFI loader file, and initial user setup passed.")


if __name__ == "__main__":
    main()
