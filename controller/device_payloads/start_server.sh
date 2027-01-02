#!/system/bin/sh
# EchoMuse start script — A/B slot aware with auto-rollback.
#
# Retry policy: if the server exits in under MIN_RUNTIME seconds,
# it counts as a failed start. After MAX_ATTEMPTS consecutive fast
# exits the inactive slot is restored via symlink and the script
# exits cleanly so Android init restarts it with the old binary.
#
# If the server runs for >= MIN_RUNTIME seconds, the attempt counter
# resets — this was a successful start that crashed later (operational
# failure, not deployment failure), so we just restart without rollback.
#
# A start can also succeed and be useless: firmware that runs for days and
# cannot reach its controller never exits, so nothing above catches it, and an
# Echo in another house then needs someone with a cable. So the controller
# writes $TRIAL, naming the slot, before it switches slots, and removes it once
# the Echo is back and answers over the shell. Still there after TRIAL_SECS, or
# after TRIAL_STARTS starts of this script, the old slot is restored.

MAX_ATTEMPTS=3
MIN_RUNTIME=15   # seconds below which an exit is treated as a failed start
TRIAL=/data/local/etc/echomuse/firmware.trial   # em_firmware_trial.MARK
TRIAL_SECS=600                                  # em_firmware_trial.TRIAL_S
TRIAL_STARTS=3

# ── Wait for echoaudioservice, but only where Android exists ─────────────────
#
# This wait is for Amazon's audio service to bring the codec up before we take
# it. On emOS there is no Android userspace and no echoaudioservice, so the
# loop can never succeed and always runs its full 120 seconds — measured as a
# 126s delay from boot to a working assistant, every boot, for a service that
# will never appear. The firmware configures the codec's DAPM routes itself
# now (internal/bindings/codec), so there is nothing to wait for there either.
#
# The test is whether ANDROID is running, not whether this is emOS: the same
# script has to be correct on both for as long as both are supported, and a
# build flag would mean two artifacts to keep in step. /dev/__properties__ is
# Android's property service — present on FireOS, absent without it — so it
# tests the thing the wait actually depends on.
if [ -e /dev/__properties__ ]; then
    i=0
    while [ $i -lt 120 ]; do
        pid=$(ps | grep echoaudio | grep -v grep)
        if [ -n "$pid" ]; then
            sleep 5
            break
        fi
        sleep 2
        i=$((i + 2))
    done
fi

# ── Hardware init ─────────────────────────────────────────────────────────────
ip link set p2p0 down

# Prevent WiFi suspension
echo "EchoMuse" > /sys/power/wake_lock

# Mixer controls are named, never numbered: the FireOS 6 kernel shifts ids
# from ~161 on, so a number can name a different control there (#546).
# Speaker mixer init
tinymix -D 0 "Audio_I2S1_Setting" On
tinymix -D 0 "HP DAC Playback Switch" 1 1
tinymix -D 0 "MFP Gpio Mute" On
tinymix -D 0 "PCM Playback Volume" 100 100

# Mic gain — equalised across all four ADCs (A/B/C/D)
for adc in A B C D; do
    tinymix -D 0 "ADC_$adc Digital Volume Control" 88 88
    tinymix -D 0 "ADC_$adc MICPGA Volume Ctrl" 40 40
done

# Kill by PID only. `kill $(ps | grep ledcontroller)` handed kill every field
# of the line, so it also signalled the PPID and whatever VSIZE/RSS happened
# to equal a live PID. The PID is the first numeric field in both layouts
# this runs under: toolbox (USER PID PPID ...) and busybox (PID USER ...).
ps | while read -r line; do
    case "$line" in *ledcontroller*) ;; *) continue ;; esac
    for f in $line; do
        case "$f" in
            ''|*[!0-9]*) ;;
            *) kill "$f" 2>/dev/null; break ;;
        esac
    done
done

# ── Log size cap ──────────────────────────────────────────────────────────────
# /tmp is RAM-backed and everything below only ever appends — without a cap
# server.log grows until reboot (45MB observed, 2026-07-07). Past MAX_LOG,
# keep the newest KEEP_LOG bytes in server.log.1 and truncate in place; the
# server's O_APPEND fd (from >>) just continues writing at the new EOF, so
# no restart is needed and total log footprint stays bounded at ~5.5MB.
LOG=/tmp/server.log
MAX_LOG=5242880    # 5MB
KEEP_LOG=524288    # 512KB carried into server.log.1
(
    while true; do
        sleep 300
        SIZE=$(wc -c < "$LOG" 2>/dev/null)
        if [ -n "$SIZE" ] && [ "$SIZE" -gt $MAX_LOG ]; then
            tail -c $KEEP_LOG "$LOG" > "${LOG}.1" 2>/dev/null
            : > "$LOG"
            echo "[start_server] Log trimmed: ${SIZE} bytes (tail kept in ${LOG}.1)" >> "$LOG"
        fi
    done
) &
TRIM_PID=$!

# ── Persistent supervisor log ────────────────────────────────────────────────
# Everything above logs to /tmp, which is RAM-backed and therefore wiped by
# the reboot you perform to recover from a device that will not come back.
# The evidence needed to diagnose a failed restart is destroyed by the act of
# recovering from it (learned the hard way 2026-08-01).
#
# So the SUPERVISOR's own decisions — and only those — also go to /data, which
# survives reboots and OTA slot flips. Not the server's output: that is 45MB a
# day and none of it is what you need. This is a handful of lines per boot.
#
# Timestamps are SECONDS SINCE BOOT, not wall clock. Echos boot with bogus
# clocks before NTP — the same reason TLS verification clamps to the firmware
# build time — and a boot-time log is precisely where the wall clock is least
# trustworthy. The wall clock is recorded alongside as a hint only.
SUP_LOG=/data/local/etc/echomuse/supervisor.log
SUP_MAX=65536      # 64KB cap — this must never be able to fill /data
SUP_KEEP=32768     # bytes retained when trimming

mkdir -p /data/local/etc/echomuse 2>/dev/null

sup_log() {
    # Trim BEFORE appending, so a crash-loop writing every few seconds can
    # never grow past the cap between checks.
    # -f guard, not just 2>/dev/null: the redirect failure is reported by the
    # shell before wc runs, so a missing file would print to stderr on the
    # first write of every boot.
    if [ -f "$SUP_LOG" ]; then
        SIZE=$(wc -c < "$SUP_LOG" 2>/dev/null)
    else
        SIZE=0
    fi
    if [ "$SIZE" -gt $SUP_MAX ]; then
        tail -c $SUP_KEEP "$SUP_LOG" > "${SUP_LOG}.tmp" 2>/dev/null
        mv "${SUP_LOG}.tmp" "$SUP_LOG" 2>/dev/null
    fi
    # Shell built-ins only. `cut` is not on this device's PATH — the first
    # version of this used it and logged an empty uptime, quietly losing the
    # one timestamp that is trustworthy at boot.
    UP=""
    if [ -r /proc/uptime ]; then
        read UP _REST < /proc/uptime 2>/dev/null
        UP=${UP%.*}
    fi
    echo "up=${UP}s wall=$(date '+%Y-%m-%d %H:%M:%S') $*" >> "$SUP_LOG"
}

sup_log "boot slot=$(readlink /data/local/bin/server 2>/dev/null)"

# ── Board tuning (emOS only) ─────────────────────────────────────────────────
# Without Android nothing applies the vendor's thermal profile or hotplug
# thresholds, so the firmware does it once per boot (pkg/board). On FireOS
# thermal_manager already has. The marker check matters: a binary without this
# mode ignores the argument and would start a second server. Capped at 15s so
# it can never hold up the server; a failure leaves the kernel defaults, which
# are the stricter setting.
if [ ! -e /dev/__properties__ ] && grep -q EM_PLATFORM_INIT_V1 /data/local/bin/server 2>/dev/null; then
    # stderr apart: FireOS 5's linker prints warnings there first, and the
    # supervisor log keeps only the first line of the result.
    /data/local/bin/server platform-init > /tmp/platform-init.log 2>/tmp/platform-init.err &
    PI_PID=$!
    i=0
    while kill -0 $PI_PID 2>/dev/null && [ $i -lt 15 ]; do
        sleep 1
        i=$((i + 1))
    done
    kill -9 $PI_PID 2>/dev/null
    wait $PI_PID
    PI_RC=$?
    PI_OUT=""
    read PI_OUT < /tmp/platform-init.log 2>/dev/null
    sup_log "platform-init rc=$PI_RC $PI_OUT"
fi

# ── Amp safety ────────────────────────────────────────────────────────────────
# Mute + amp off whenever the server is not running. The server does this
# itself on SIGTERM (PcmSpeaker.Close), but SIGKILL/panic paths skip it —
# and an enabled amp on an idle DAC produces audible hiss for as long as
# the server is down (between OTA slots was the worst case). Idempotent;
# the server re-enables the amp in its own startup sequence.
amp_off() {
    tinymix -D 0 "PCM Playback Volume" 0 0 2>/dev/null
    tinymix -D 0 "Ext_Speaker_Amp_Switch" Off 2>/dev/null
}

# ── Signal handling ───────────────────────────────────────────────────────────
# Forward SIGTERM/SIGINT to the server subprocess so Android init can
# cleanly stop the service (exec is no longer used, so init signals us).
# Wait for the server to finish its own graceful shutdown, then amp_off
# as belt-and-braces. The log-trim loop dies with us too.
SERVER_PID=0
trap 'sup_log "term signalled — supervisor exiting"; kill $SERVER_PID $TRIM_PID 2>/dev/null; wait $SERVER_PID 2>/dev/null; amp_off; exit 0' TERM INT

# ── Going back to the other slot ──────────────────────────────────────────────
flush() { busybox sync 2>/dev/null || sync 2>/dev/null; }

# flip_back <why>: point the symlink at the other slot. Fails, changing
# nothing, when there is no usable other slot.
flip_back() {
    CURRENT=$(readlink /data/local/bin/server 2>/dev/null)
    case "$CURRENT" in
        server_a) FALLBACK=server_b ;;
        server_b) FALLBACK=server_a ;;
        *)
            echo "[start_server] Unknown slot '$CURRENT' — cannot auto-rollback" >> /tmp/server.log
            sup_log "cannot roll back — unknown slot '$CURRENT'"
            return 1
            ;;
    esac
    # Verify the fallback exists and is executable before committing
    if [ ! -x "/data/local/bin/$FALLBACK" ]; then
        echo "[start_server] Fallback slot $FALLBACK missing or not executable — cannot auto-rollback" >> /tmp/server.log
        sup_log "cannot roll back — fallback $FALLBACK missing"
        return 1
    fi
    echo "[start_server] Auto-rollback: $CURRENT → $FALLBACK $1" >> /tmp/server.log
    ln -sf "$FALLBACK" /data/local/bin/server
    rm -f "$TRIAL"
    flush
    sup_log "rollback $CURRENT -> $FALLBACK $1"
}

# ── Firmware on trial ─────────────────────────────────────────────────────────
uptime_s() {
    UP=0
    if [ -r /proc/uptime ]; then
        read UP _REST < /proc/uptime 2>/dev/null
        UP=${UP%.*}
    fi
}

# on_trial: does the mark name the slot about to run? A mark naming the other
# slot is left over (the switch never happened, or was undone) and is removed.
# The clock starts once per slot, so restarts of the server do not extend it;
# two updates in one run of this script always change slot.
TRIAL_FOR=""
on_trial() {
    if [ ! -f "$TRIAL" ]; then
        TRIAL_FOR=""
        return 1
    fi
    T_SLOT=""; T_STARTS=""
    read T_SLOT T_STARTS < "$TRIAL"
    if [ "$T_SLOT" != "$(readlink /data/local/bin/server 2>/dev/null)" ]; then
        rm -f "$TRIAL"
        TRIAL_FOR=""
        return 1
    fi
    if [ "$TRIAL_FOR" != "$T_SLOT" ]; then
        TRIAL_FOR=$T_SLOT
        uptime_s
        TRIAL_END=$(( UP + TRIAL_SECS ))
        sup_log "trial $T_SLOT — ${TRIAL_SECS}s to reach the controller"
    fi
    return 0
}

# trial_watch <pid> <seconds>: stop a server whose trial runs out. It leaves by
# itself when the trial is settled or the server has gone, so nothing has to
# kill it later by a PID that may by then be somebody else's.
trial_watch() {
    LEFT=$2
    while [ "$LEFT" -gt 0 ]; do
        sleep 5
        LEFT=$(( LEFT - 5 ))
        [ -f "$TRIAL" ] || return
        kill -0 "$1" 2>/dev/null || return
    done
    kill "$1" 2>/dev/null
    LEFT=10
    while [ "$LEFT" -gt 0 ]; do
        sleep 1
        LEFT=$(( LEFT - 1 ))
        kill -0 "$1" 2>/dev/null || return
    done
    kill -9 "$1" 2>/dev/null
}

# Starts of this script are counted in the mark, because firmware that takes
# the whole Echo down with it never lasts TRIAL_SECS.
if on_trial; then
    case "$T_STARTS" in ''|*[!0-9]*) T_STARTS=0 ;; esac
    T_STARTS=$(( T_STARTS + 1 ))
    if [ "$T_STARTS" -gt "$TRIAL_STARTS" ]; then
        flip_back "after $TRIAL_STARTS starts without reaching the controller" || rm -f "$TRIAL"
    else
        echo "$T_SLOT $T_STARTS" > "$TRIAL.tmp" && mv "$TRIAL.tmp" "$TRIAL"
        flush
    fi
fi

# ── Retry loop with auto-rollback ─────────────────────────────────────────────
attempt=0

while true; do
    if on_trial; then
        uptime_s
        TRIAL_LEFT=$(( TRIAL_END - UP ))
        # 2s of slack: the watcher counts sleeps and this reads the clock.
        if [ "$TRIAL_LEFT" -le 2 ]; then
            flip_back "after ${TRIAL_SECS}s without reaching the controller" || rm -f "$TRIAL"
            TRIAL_FOR=""
            TRIAL_LEFT=0
            attempt=0
        fi
    else
        TRIAL_LEFT=0
    fi

    START_TIME=$(date +%s)

    /data/local/bin/server >> /tmp/server.log 2>&1 &
    SERVER_PID=$!
    sup_log "start pid=$SERVER_PID slot=$(readlink /data/local/bin/server 2>/dev/null)"
    if [ "$TRIAL_LEFT" -gt 0 ]; then
        trial_watch "$SERVER_PID" "$TRIAL_LEFT" &
    fi
    wait $SERVER_PID
    EXIT_CODE=$?

    # Server is down — silence the amp until the next start (or forever,
    # if this turns out to be the rollback/give-up path).
    amp_off

    END_TIME=$(date +%s)
    RUNTIME=$(( END_TIME - START_TIME ))

    if [ $RUNTIME -ge $MIN_RUNTIME ]; then
        # Ran long enough — not a deployment failure.
        # Reset counter and restart (handles operational crashes).
        attempt=0
        echo "[start_server] Server ran ${RUNTIME}s before exit (code $EXIT_CODE) — restarting" >> /tmp/server.log
        sup_log "exit pid=$SERVER_PID code=$EXIT_CODE ran=${RUNTIME}s — restarting"
        sleep 2
        continue
    fi

    attempt=$(( attempt + 1 ))
    echo "[start_server] Fast exit ${attempt}/${MAX_ATTEMPTS}: runtime=${RUNTIME}s exit=$EXIT_CODE" >> /tmp/server.log
    sup_log "fast-exit ${attempt}/${MAX_ATTEMPTS} code=$EXIT_CODE ran=${RUNTIME}s"

    if [ $attempt -lt $MAX_ATTEMPTS ]; then
        sleep 3
        continue
    fi

    # ── Auto-rollback ─────────────────────────────────────────────────────────
    if ! flip_back "after $MAX_ATTEMPTS failed starts"; then
        sup_log "giving up — supervisor exiting"
        exit 1
    fi

    # Exit cleanly — Android init will restart the service, now using $FALLBACK
    exit 0
done
