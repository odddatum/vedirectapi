### Hardware watchdog

**Enable the kernel module and config:**

bash

```bash
# Load the watchdog module now
sudo modprobe bcm2835_wdt
# Make it load on every boot
echo "bcm2835_wdt" | sudo tee -a /etc/modules
# Install the watchdog daemon
sudo apt update
sudo apt install watchdog
```

**Edit `/etc/watchdog.conf`** — uncomment/set these lines:

```
watchdog-device = /dev/watchdog
watchdog-timeout = 15
max-load-1 = 24
```

The `watchdog-timeout = 15` means if the daemon doesn't "kick" the watchdog for 15 seconds (because the system is hung), it force-reboots. `max-load-1` is optional — it'll also reboot if load average gets silly high, which you can drop if you don't want that behaviour.

**Enable and start it:**

bash

```bash
sudo systemctl enable watchdog
sudo systemctl start watchdog
sudo systemctl status watchdog
```

1. Network watchdog (WiFi/connectivity check)

This is better as a systemd service + timer than cron — you get logging via `journalctl` for free.

**Create the script:**

bash

```bash
sudo nano /usr/local/bin/netcheck.sh
```

bash

```bash
#!/bin/bash
# Checks connectivity; reboots WiFi interface, then reboots Pi if that fails too

TARGET="100.x.x.x"   # <- your Tailscale peer IP, or your gateway IP
LOGFILE="/var/log/netcheck.log"
FAIL_COUNT_FILE="/tmp/netcheck_fails"

if ping -c 2 -W 5 "$TARGET" > /dev/null 2>&1; then
    echo "0" > "$FAIL_COUNT_FILE"    
    exit 0
fi# Failed - increment counter
FAILS=$(cat "$FAIL_COUNT_FILE" 2>/dev/null || echo 0)
FAILS=$((FAILS + 1))
echo "$FAILS" > "$FAIL_COUNT_FILE"

echo "$(date): ping to$TARGET failed (attempt$FAILS)" >> "$LOGFILE"

if [ "$FAILS" -ge 3 ]; then
    echo "$(date): 3 consecutive failures - rebooting" >> "$LOGFILE"    
    echo "0" > "$FAIL_COUNT_FILE"    
    sudo /sbin/reboot
 elif [ "$FAILS" -eq 1 ]; then    
	  echo "$(date): restarting wlan0" >> "$LOGFILE"    
	  sudo /sbin/ip link set wlan0 down    
	  sleep 2    
	  sudo /sbin/ip link set wlan0 up
fi
```

bash

```bash
sudo chmod +x /usr/local/bin/netcheck.sh
```

Swap `TARGET` for your Tailscale peer's IP (find it with `tailscale status` on the NUC) — that's a better check than the gateway, since it confirms the *whole path* is working, not just the local hop to the router.

**Create the systemd service:**

bash

```bash
sudo nano /etc/systemd/system/netcheck.service
```

ini

```
[Unit]
Description=Network connectivity check
After=network.target

[Service]
Type=oneshot
ExecStart=/usr/local/bin/netcheck.sh
```

**Create the timer:**

bash

```bash
sudo nano /etc/systemd/system/netcheck.timer
```

ini

```
[Unit]
Description=Run netcheck every 5 minutes

[Timer]
OnBootSec=2min
OnUnitActiveSec=5min

[Install]
WantedBy=timers.target
```

**Enable it:**

bash

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now netcheck.timer
sudo systemctl list-timers netcheck.timer
```

**Watch it work:**

bash

```bash
tail -f /var/log/netcheck.log
journalctl -u netcheck.service -f
```

#### Logic summary

- 1st failure → bounce `wlan0` (cheap fix for most WiFi drops)
- 3rd consecutive failure (~15 min of no connectivity) → hard reboot
- Hardware watchdog runs independently underneath — catches full kernel hangs that the network script can't (since if it's hung, the script won't even run)

One note: since `netcheck.sh` calls `sudo`, make sure the user running it has passwordless sudo for `/sbin/ip` and `/sbin/reboot` specifically (rather than opening up all of sudo), or just run the systemd service as root, which it will by default since no `User=` is specified above.
