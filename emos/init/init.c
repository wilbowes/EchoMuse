/*
 * First-boot init for biscuit: bring up a serial console over USB.
 *
 * Depends on nothing but the kernel — no shell, no shebang, no busybox, no
 * dynamic loader. An earlier busybox-script version produced no evidence at
 * all on three boots, which is indistinguishable from a kernel that never
 * started and cost most of a day to tell apart. Every step appends to a
 * progress trail on the cache partition, because on this device that trail is
 * the only diagnostic channel: no UART without opening the case, and the LED
 * ring is animated by the kernel's own is31fl3236 driver (its boot_animation
 * attribute, at i2c-0 0x3f) until userspace clears it, so it reports nothing
 * about our progress. It is not the LP55231 an earlier version of this comment
 * named — those probes fail with -6 on this board.
 *
 * ACM rather than adbd, deliberately. adbd needs functionfs descriptors and
 * Android's property service; with the gadget configured and adbd running,
 * android_usb sat at DISCONNECTED for ten seconds straight. f_acm needs no
 * daemon at all — the kernel exposes /dev/ttyGS0 and we put a shell on it.
 * The recipe is copied from the device's own init.mt8163.usb.rc.
 */
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <net/if.h>
#include <netinet/in.h>
#include <poll.h>
#include <signal.h>
#include <stdlib.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/file.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/mount.h>
#include <sys/reboot.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <stdint.h>
#include <sys/syscall.h>
#include <sys/sysmacros.h>
#include <linux/reboot.h>
#include <mtd/mtd-user.h>
#include <mtd/ubi-user.h>
#include <sys/wait.h>

/* Overridable so mtdcheck.c can exercise real MTD code paths with a fake
 * flash double (bad blocks, erase/write errors, ECC failures, BCB wrap). */
#ifndef MTD_IOCTL
#define MTD_IOCTL ioctl
#endif
#ifndef MTD_PWRITE
#define MTD_PWRITE pwrite
#endif
#ifndef UBI_IOCVOLCRBLK
struct ubi_blkcreate_req { int8_t padding[128]; } __attribute__((packed));
#define UBI_IOCVOLCRBLK _IOW('O', 7, struct ubi_blkcreate_req)
#endif
#ifndef UBI_IOCVOLRMBLK
#define UBI_IOCVOLRMBLK _IO('O', 8)
#endif
#include <termios.h>
#include <time.h>
#include <unistd.h>

#define CACHE     "/dev/block/mmcblk0p15"
#define USBDIR    "/sys/class/android_usb/android0"
#define TTY       "/dev/ttyGS0"
/* The raw trail fits in the 1024 bytes before ext4's superblock, the only
 * part of the cache filesystem ext4 never reads or writes. Writing from 1024
 * destroyed the superblock on every boot: biscuit's cache recovers it from a
 * backup group, the donut's 32 MB single-group cache has none (2026-10-24). */
#define TRAIL_RAW 1024
/* The whole trail, once /data is mounted. */
#ifndef TRAILFILE
#define TRAILFILE "/data/emos/trail"
#endif


/* Device nodes, made from what the kernel says it registered.
 *
 * There is no devtmpfs on this kernel — Android's /dev is a tmpfs populated by
 * ueventd from uevents, and we do not run ueventd. So we read the same thing
 * ueventd would: every registered device has /sys/dev/{char,block}/MAJ:MIN,
 * and its uevent gives MAJOR, MINOR, DEVNAME and, for the few that want
 * something other than root-only, DEVMODE. That is devtmpfs's own recipe.
 *
 * It replaced a table of numbers read off a biscuit, which was right on
 * biscuit and wrong everywhere else: majors such as ttyGS's are allocated at
 * boot, so on the Echo Dot 3 ttyGS0 is 246:0 and 247:0 is the jack detector.
 * The console's shell opened that and the USB console sat silent (41C8,
 * 2026-10-24). The sound minors differ by board as well.
 *
 * A device registered after a walk has no node until the next one, so init
 * walks again where drivers are known to appear: around the WiFi chip's
 * bring-up, and while waiting for the console's tty. A walk only adds nodes,
 * so repeating it is safe.
 */
/* Overridable so devcheck.c can drive the walk off-target. */
#ifndef SYSDEV
#define SYSDEV  "/sys/dev"
#endif
#ifndef DEVROOT
#define DEVROOT "/dev"
#endif

/* SSH paths, overridable for sshcheck.c; see ssh_main(). */
#ifndef SSH_DIR
#define SSH_DIR    "/data/local/etc/echomuse/ssh"
#endif
#ifndef SSH_HOME
#define SSH_HOME   "/run/ssh"
#endif
/* The login shell tinysshd is given: SSH_SH with the console's bionic env. */
#define SSH_LOGIN  SSH_HOME "/login"
#ifndef SSH_SAFE_TOP
#define SSH_SAFE_TOP "/"
#endif
/* A bare tmpfs is 1777; tinysshd refuses keys under a dir others can write. */
#define RUN_MOUNT_OPTS "size=4m,mode=0755"
#ifndef SSH_PASSWD
#define SSH_PASSWD "/etc/passwd"
#endif
#ifndef SSH_BIN
#define SSH_BIN    "/sbin/tinysshd"
#endif
#ifndef SSH_PORT
#define SSH_PORT   22
#endif
#ifndef SSH_SH
#define SSH_SH     "/system/bin/sh"
#endif
#ifndef FW_MARK
#define FW_MARK    "/run/fw-up"
#endif
#define SSH_POLL_S   2
#define SSH_MAX_CONN 4

/* Where one uevent's node goes and what it is. 0 on success; -1 for a device
 * with no node, or a name we refuse to turn into a path. */
static int uevent_node(const char *ev, int block, char *path, size_t plen,
                       unsigned *maj, unsigned *min, mode_t *mode)
{
    int have_maj = 0, have_min = 0;
    const char *name = NULL;
    size_t nlen = 0;
    *mode = 0600;
    for (const char *l = ev; *l; ) {
        const char *e = strchr(l, '\n');
        size_t len = e ? (size_t)(e - l) : strlen(l);
        if (len > 6 && !strncmp(l, "MAJOR=", 6)) {
            *maj = (unsigned)strtoul(l + 6, NULL, 10);
            have_maj = 1;
        } else if (len > 6 && !strncmp(l, "MINOR=", 6)) {
            *min = (unsigned)strtoul(l + 6, NULL, 10);
            have_min = 1;
        } else if (len > 8 && !strncmp(l, "DEVNAME=", 8)) {
            name = l + 8;
            nlen = len - 8;
        } else if (len > 8 && !strncmp(l, "DEVMODE=", 8)) {
            unsigned long m = strtoul(l + 8, NULL, 8);
            if (m <= 0777)
                *mode = (mode_t)m;
        }
        l += len + (e ? 1 : 0);
    }
    if (!have_maj || !have_min || !name || !nlen)
        return -1;
    /* The name becomes a path under /dev, so it may not climb out of it. */
    if (name[0] == '/')
        return -1;
    for (size_t i = 0; i < nlen; i++) {
        if (name[i] <= ' ' || name[i] > '~')
            return -1;
        if (name[i] == '.' && (i == 0 || name[i - 1] == '/') &&
            i + 1 < nlen && name[i + 1] == '.' &&
            (i + 2 == nlen || name[i + 2] == '/'))
            return -1;
    }
    int n = snprintf(path, plen, "%s/%s%.*s", DEVROOT, block ? "block/" : "",
                     (int)nlen, name);
    return n > 0 && (size_t)n < plen ? 0 : -1;
}

/* mkdir -p for the directories above a node, e.g. /dev/snd. */
static void mkparents(const char *path)
{
    char d[160];
    snprintf(d, sizeof d, "%s", path);
    for (char *s = d + 1; *s; s++) {
        if (*s != '/')
            continue;
        *s = 0;
        mkdir(d, 0755);
        *s = '/';
    }
}

/* Make a node for every registered device that lacks one. Returns how many
 * were made. */
static int mknodes(void)
{
    static const char *const kinds[] = { "char", "block" };
    int made = 0;
    /* mknod's mode is masked by the umask: under 022 /dev/null comes out 0644,
     * which is how dhcpcd's hook script once could not write to it. The mask
     * is put back afterwards because every child inherits it, and a PID 1
     * left at 0 made the syslog and anything a shell created world-writable. */
    mode_t old = umask(0);
    for (int k = 0; k < 2; k++) {
        char dir[64];
        /* Fits as "/sys/dev"; checked because devcheck.c points SYSDEV at a
         * temporary directory, and a truncated one is some other directory. */
        int dn = snprintf(dir, sizeof dir, "%s/%s", SYSDEV, kinds[k]);
        if (dn < 0 || (size_t)dn >= sizeof dir)
            continue;
        DIR *d = opendir(dir);
        if (!d)
            continue;
        struct dirent *de;
        while ((de = readdir(d))) {
            if (de->d_name[0] == '.')
                continue;
            char p[160], ev[512], path[160];
            /* A truncated path is a wrong path: skip the entry. GCC 13 flags
             * it unchecked. */
            int pn = snprintf(p, sizeof p, "%s/%s/uevent", dir, de->d_name);
            if (pn < 0 || (size_t)pn >= sizeof p)
                continue;
            int fd = open(p, O_RDONLY);
            if (fd < 0)
                continue;
            ssize_t n = read(fd, ev, sizeof ev - 1);
            close(fd);
            if (n <= 0)
                continue;
            ev[n] = 0;
            /* Set by uevent_node whenever it returns 0; zeroed only because
             * GCC cannot see that (-Wmaybe-uninitialized). */
            unsigned ma = 0, mi = 0;
            mode_t mode;
            if (uevent_node(ev, k, path, sizeof path, &ma, &mi, &mode))
                continue;
            mkparents(path);
            if (mknod(path, (k ? S_IFBLK : S_IFCHR) | mode, makedev(ma, mi)) == 0)
                made++;
        }
        closedir(d);
    }
    umask(old);
    return made;
}

/* ── The boot progress ring ──────────────────────────────────────────────────
 *
 * The twelve-LED ring is an is31fl3236 at i2c-0 0x3f, driven by writing 12
 * RGB triplets as ASCII hex to its `frame` attribute — the same interface the
 * firmware's LED binding uses, so nothing here is a new mechanism.
 *
 * Until userspace clears `boot_animation` the kernel driver runs its own
 * orbiting animation: a dark blue ring with one lighter segment travelling
 * round it. That animation and the bootloader's ring before it are the only
 * things a user sees until we arrive, and it fights any frame we write — so
 * the ring is claimed as the FIRST thing init does, before any step that can
 * fail.
 *
 * What replaces it is deliberately a CONTINUATION of it rather than a
 * different display: the same two blues, a lighter head leading a dark blue
 * trail, in the same direction at the same rate. The head's position is the
 * boot's progress — twelve stages, one LED each, arriving back at the bottom
 * as the network comes up.
 *
 * The head moves continuously rather than in twelve jumps, and that is the
 * whole point of it. Stages are nothing like evenly spaced in time — linking
 * busybox applets is instant, fsck and WiFi association are seconds — so a
 * head that moved only on stage completion would sit motionless through
 * exactly the parts of the boot someone is most likely to read as hung. It
 * therefore eases towards the next stage and DECELERATES as it approaches,
 * never arriving until that stage really completes, and completing one gives
 * it a visible kick forward. It is never still, and it never claims progress
 * that has not happened.
 *
 * Rendering a fractional position on twelve LEDs is a cross-fade between the
 * two segments either side of it, which is also what makes it read as the same
 * object as the kernel's orbit rather than a chunky imitation of one.
 *
 * A stage that fails turns the head red and stops it. That is a clue, not a
 * diagnosis: the trail on the cache partition is the diagnosis.
 *
 * The animation runs in a FORKED CHILD holding the ring on its own ticker,
 * because everything it renders over — fsck, mounts, association — blocks PID
 * 1 for seconds at a time. The parent only ever publishes the stage it has
 * reached into shared memory; it never writes a frame while the child lives.
 */
/* Found by the i2c device's name, as the firmware finds it (device/pkg/board
 * I2CDevice): biscuit's sits at 11007000.i2c, the donut's at
 * platform/soc/11009000.i2c, and a path that misses leaves the kernel's own
 * animation running for ever. Biscuit's path is the fallback.
 *
 * LEDDIR is overridable so the ring animation can be rendered and checked
 * off-target (emos/init/ringsim.c); defined, it is used as given. */
#define LED_DRIVER  "is31fl3236"
#define LED_FALLBACK "/sys/devices/soc/11007000.i2c/i2c-0/0-003f"
#define LED_N  12

static char led_dir_buf[256];

/* Resolved once, in led_claim before the animator forks, so both share it. */
static const char *led_dir(void)
{
    if (led_dir_buf[0])
        return led_dir_buf;
#ifdef LEDDIR
    snprintf(led_dir_buf, sizeof led_dir_buf, "%s", LEDDIR);
#else
    int found = 0;
    DIR *d = opendir("/sys/bus/i2c/devices");
    struct dirent *e;
    while (d && (e = readdir(d))) {
        char p[256], name[64];
        int pn = snprintf(p, sizeof p, "/sys/bus/i2c/devices/%s/name", e->d_name);
        if (pn < 0 || (size_t)pn >= sizeof p)
            continue;
        int fd = open(p, O_RDONLY);
        if (fd < 0)
            continue;
        ssize_t n = read(fd, name, sizeof name - 1);
        close(fd);
        if (n <= 0)
            continue;
        name[n] = 0;
        name[strcspn(name, "\n")] = 0;
        if (strcmp(name, LED_DRIVER) == 0 && !found++) {
            int ln = snprintf(led_dir_buf, sizeof led_dir_buf,
                              "/sys/bus/i2c/devices/%s", e->d_name);
            /* Truncated, it names some other directory: use the fallback. */
            if (ln < 0 || (size_t)ln >= sizeof led_dir_buf)
                found = 2;
        }
    }
    if (d)
        closedir(d);
    if (found != 1)
        snprintf(led_dir_buf, sizeof led_dir_buf, "%s", LED_FALLBACK);
#endif
    return led_dir_buf;
}

/* led_dir()/leaf, for the four attributes the ring is driven through. */
static int led_open(const char *leaf, int flags)
{
    char p[300];
    snprintf(p, sizeof p, "%s/%s", led_dir(), leaf);
    return open(p, flags);
}

/* Defined further down; declared here so the orbit probe and the stage marks
 * can record into the boot trail and the network log. */
static void note(const char *fmt, ...);
static void netlog(const char *fmt, ...);
static long mono_ms(void);

/* ── The orbit, as measured off EFF on 2026-09-05 ────────────────────────────
 *
 * Read straight out of the driver rather than eyeballed: `frame` is a
 * read/write attribute on Amazon's 3.18 driver too, so writing 1 to
 * boot_animation on a running device replays the orbit and each frame can be
 * read back exactly as the kernel is displaying it.
 *
 *   ground     0000ff on ALL TWELVE LEDs — a complete blue ring, not a dark
 *              one with a lit segment. This is the fact the design turns on:
 *              anything of ours that leaves LEDs dark is a hard cut at the
 *              handover, however well the colours match.
 *   head       00ffff — cyan. Not a lighter blue.
 *   direction  rising physical index, wrapping 11 -> 0.
 *   rate       109ms per step, min 100 max 120 over 13 clean transitions;
 *              1.31s per revolution.
 *
 * Sampling at 100ms first suggested exactly one step per sample, which is the
 * signature of aliasing rather than a measurement — hence the second pass at
 * full speed against /proc/uptime.
 *
 * LED_BOTTOM is settled differently: the ring's existing fill starts at the
 * LED just left of bottom centre and this one starts there too (Wil,
 * 2026-09-05). Twelve LEDs at 30° put none at dead bottom, so the bottom is
 * the GAP between positions 0 and 11, and the finale's arms are the pairs
 * either side of it.
 */
/* Physical index of logical 0 — the LED just left of 6 o'clock, which is
 * position 1 when the ring is numbered 1-12 the way it physically sits.
 *
 * It was 0, and that was one LED out: the takeover landed on position 2 rather
 * than position 1, and every arm of the closing sweep was rotated with it, so
 * the two sides met right of 12 o'clock instead of across it. Confirmed from
 * the device — the kernel starts its orbit on physical 0, which is seen as
 * position 2 (Wil, from video, 2026-09-05). */
#define LED_BOTTOM 11
#define LED_DIR    1        /* +1: the orbit runs on rising physical index */
#define ORBIT_STEP_MS 109   /* measured; the wind-in matches this exactly */
/* Sampling the kernel's own frames before we stop it. OFF: it has done its
 * job — the palette and rate above are measured and written down — and it
 * costs ~400ms of every boot plus ten lines of the trail. Turn it back on if
 * the orbit ever needs re-measuring, on this board or another. */
#define ORBIT_PROBE 0

/* The orbit's ring, which is also what the tail repaints it with. Biscuit's
 * kernel draws these; the donut's draws 0000C1 and 00FFC1 (41C8,
 * 2026-10-25), so led_claim reads both off the orbit it is taking over
 * (orbit_learn) and these are what is used when there is none to read. */
static unsigned char C_ORBIT[3]  = { 0x00, 0x00, 0xFF };
static unsigned char C_HEAD[3]   = { 0x00, 0xFF, 0xFF }; /* the orbit's head */
static const unsigned char C_FAIL[3]   = { 0xFF, 0x00, 0x00 };
static const unsigned char C_AMBER[3]  = { 0xFF, 0x60, 0x00 };
/* Cyan is already full on two channels, so the only way UP is toward white —
 * adding red is what "brighter" means once green and blue are at 0xFF. */
static const unsigned char C_PEAK[3]   = { 0xFF, 0xFF, 0xFF };

#define SUB       256                  /* sub-LED position units */
#define TICK_MS   33                   /* ~30fps; 36 bytes of i2c per frame */
#define CREEP     ((SUB * 7) / 10)     /* how far into the next segment the
                                        * head may run while its stage is
                                        * still going. Under one whole LED, so
                                        * it can never reach a checkpoint the
                                        * boot has not actually passed. */
/* How far the head falls back toward the ground colour at the bottom of its
 * breath. Two depths, because the breath is doing two different jobs.
 *
 * While the head is TRAVELLING it only has to look alive, and the movement
 * carries that on its own — a deep pulse there would compete with the motion.
 * Once it parks on position 12 and waits for the network, the breath is the
 * only thing happening at all, for 27.6 seconds of a 35 second boot, so it has
 * to actually read: 65% was measured on the device as not noticeable (Wil,
 * 2026-09-05). Parked it swings most of the way back to blue, and slower, so
 * it reads as waiting rather than as activity. */
#define BREATH_MIN     ((SUB * 13) / 20)   /* moving: 65%, a shimmer */
#define BREATH_PARKED  ((SUB *  1) / 5)    /* parked: 20%, a throb   */
#define BREATH_MS         2400
#define BREATH_PARKED_MS  3600

enum { ANIM_RUN = 0, ANIM_FAIL, ANIM_FINISH, ANIM_OFF, ANIM_DONE };

struct ledshm {
    volatile int stage;                /* stages completed, 0..LED_N */
    volatile int mode;
};
static struct ledshm *ledst;
static pid_t led_pid = -1;
static pid_t main_pid;
static int bootstep;

static const char HEXD[] = "0123456789ABCDEF";

static void puthex(char *o, unsigned char v)
{
    o[0] = HEXD[v >> 4];
    o[1] = HEXD[v & 15];
}

/* Write one frame, mapping LOGICAL positions (0 = bottom, rising the way the
 * orbit travels) onto physical LED indices. Every animation here is written in
 * logical space so the geometry lives in exactly one place.
 *
 * Note the hex is laid down two characters at a time rather than with
 * snprintf: the physical indices are not visited in order, so a terminating
 * NUL would land on the first character of a slot that had already been
 * written. */
static void led_write(const unsigned char f[LED_N][3])
{
    char hex[LED_N * 6];
    for (int i = 0; i < LED_N; i++) {
        int p = (LED_BOTTOM + LED_DIR * i) % LED_N;
        if (p < 0)
            p += LED_N;
        puthex(hex + p * 6,     f[i][0]);
        puthex(hex + p * 6 + 2, f[i][1]);
        puthex(hex + p * 6 + 4, f[i][2]);
    }
    int fd = led_open("frame", O_WRONLY);
    if (fd < 0)
        return;
    /* Best effort: a missed frame is replaced by the next one. */
    (void)!write(fd, hex, sizeof hex);
    close(fd);
}

static void led_solid(const unsigned char c[3])
{
    unsigned char f[LED_N][3];
    for (int p = 0; p < LED_N; p++)
        memcpy(f[p], c, 3);
    led_write(f);
}

/* out = a, with w/SUB of b laid over it. */
static void blend(unsigned char out[3], const unsigned char a[3],
                  const unsigned char b[3], int w)
{
    for (int i = 0; i < 3; i++)
        out[i] = (unsigned char)(a[i] + ((int)b[i] - (int)a[i]) * w / SUB);
}

static void scale(unsigned char out[3], const unsigned char c[3], int w)
{
    for (int i = 0; i < 3; i++)
        out[i] = (unsigned char)(c[i] * w / SUB);
}

/* A slow rise and fall, squared so it lingers dim and peaks softly rather than
 * pulsing evenly. This is what keeps the ring alive during a stage that takes
 * seconds: the head stops travelling as it approaches the next checkpoint, but
 * it never stops moving. */
/* A dip and a return, starting at FULL.
 *
 * Phased on how long the head has been still rather than on a free-running
 * tick, and it begins at the top — so the moment the head stops, the breath
 * starts from exactly the brightness the head already had. On a free tick it
 * would jump to wherever the wave happened to be. */
static int breath(int still, int period_ms)
{
    int per = period_ms / TICK_MS;
    int x = still % per;
    int d = x < per / 2 ? per / 2 - x : x - per / 2;
    int tri = d * 2 * SUB / per;
    return tri * tri / SUB;
}

/* Where the head goes next, given the stage the boot has reached.
 *
 * Split out because ringsim USED to carry its own copy of this loop, so a cap
 * added here silently did not apply there — the drift the simulator exists to
 * make impossible. One function, called by both.
 */
static int head_advance(int head_q, int stage)
{
    if (stage > LED_N)
        stage = LED_N;
    int target = stage * SUB + (stage < LED_N ? CREEP : 0);
    /* Never past the LAST segment while the boot is still running. The creep
     * carried the head to 11.7, which renders mostly on position 0 — so it had
     * visually completed the lap and come back to the bottom with the boot
     * unfinished, and the finale then had no journey home to make. Bringing
     * the ring home is the finale's job (Wil, from video, 2026-09-05). */
    if (target > (LED_N - 1) * SUB)
        target = (LED_N - 1) * SUB;
    if (head_q >= target)
        return head_q;
    /* Exponential ease, with a floor so integer truncation cannot stall it
     * short of the target. */
    int step = (target - head_q) / 8;
    if (step < 1)
        step = 1;
    head_q += step;
    return head_q > target ? target : head_q;
}

/* head_q is a position in SUB units around the ring, 0..LED_N*SUB. `trail`
 * shows progress behind the head; during the wind-in there is none to show. */
/* still = ticks the head has been visually stationary; 0 means it is moving.
 *
 * The head is STEADY while it travels and throbs only once it stops. Both were
 * happening at once, and they say opposite things — movement means progress,
 * the throb means waiting — so overlapping them left the head restless without
 * either reading clearly (Wil, 2026-09-05).
 *
 * The head mixes between the GROUND and the head colour rather than scaling
 * toward black: scaling cyan down takes the blue channel with it, so the head
 * would go dimmer than the ring it sits on. Mixing holds blue at full and
 * moves only the green.
 */
static void anim_render(int head_q, int still, int failed, int trail)
{
    unsigned char f[LED_N][3], head[3];

    /* Parked: arrived at the last segment with the boot still running. */
    int parked = trail && head_q >= (LED_N - 1) * SUB;
    int lo     = parked ? BREATH_PARKED : BREATH_MIN;
    int mix    = still
               ? lo + breath(still, parked ? BREATH_PARKED_MS : BREATH_MS)
                      * (SUB - lo) / SUB
               : SUB;

    if (failed)
        memcpy(head, C_FAIL, 3);
    else
        blend(head, C_ORBIT, C_HEAD, mix);

    /* Parked is drawn on its own terms: the build colour all the way round and
     * JUST the pair either side of the bottom gap throbbing on top of it. No
     * comet glow on a neighbour — the head is not travelling any more, and a
     * smear beside it reads as a tail that has not finished arriving. */
    if (parked) {
        for (int p = 0; p < LED_N; p++)
            memcpy(f[p], C_ORBIT, 3);
        memcpy(f[0], head, 3);
        memcpy(f[LED_N - 1], head, 3);
        led_write(f);
        return;
    }

    /* Ahead of the head the ring is DARK, and the tail paints the orbit's own
     * blue back onto it as it goes. Carrying the lit ring through instead —
     * the first version of this — put the tail and the ground two shades of
     * the same blue apart, and on the device that read as no progress bar at
     * all (Wil, from video, 2026-09-05). The handover is covered by fading the
     * ring out rather than by keeping it lit; see anim_handover.
     *
     * The trail includes segment i itself: once the head is past the midpoint
     * that segment is the far one, taking the head's glow over whatever is
     * beneath it. Over dark it faded to black and blinked back on as trail
     * when the head reached the next segment; over the trail it fades straight
     * down to blue. While the head is nearer, i is drawn as the head anyway. */
    int i = head_q / SUB, fr = head_q % SUB;
    for (int p = 0; p < LED_N; p++) {
        if (trail && p <= i)
            memcpy(f[p], C_ORBIT, 3);
        else
            memset(f[p], 0, 3);
    }

    /* The head straddles two segments, but it is NOT a plain cross-fade: the
     * nearer LED always gets the head at full and the further one takes a
     * proportional glow, widening to two full segments as it passes the
     * midpoint. A plain cross-fade splits the head's brightness in half there,
     * and at the bottom of the breath each half falls BELOW the trail — so the
     * leading edge stops being the brightest thing on the ring and the trail
     * reads as the head. Caught in ringsim, not on hardware.
     *
     * Modulo throughout, so a head arriving at LED_N lands back on the bottom
     * rather than off the end of the ring. */
    int near = fr < SUB / 2 ? i : i + 1;
    int far  = fr < SUB / 2 ? i + 1 : i;
    int glow = fr < SUB / 2 ? fr * 2 : (SUB - fr) * 2;
    blend(f[near % LED_N], f[near % LED_N], head, SUB);
    if (glow)
        blend(f[far % LED_N], f[far % LED_N], head, glow);

    led_write(f);
}

static int hexval(char c)
{
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}

/* Read the ring as 12 physical RGB triplets; 0 when `frame` cannot be read or
 * is not 72 hex digits. */
static int frame_read(unsigned char f[LED_N][3])
{
    int fd = led_open("frame", O_RDONLY);
    if (fd < 0)
        return 0;
    char b[LED_N * 6 + 8];
    int n = read(fd, b, sizeof b - 1);
    close(fd);
    if (n < LED_N * 6)
        return 0;
    for (int i = 0; i < LED_N * 3; i++) {
        int hi = hexval(b[i * 2]), lo = hexval(b[i * 2 + 1]);
        if (hi < 0 || lo < 0)
            return 0;
        f[i / 3][i % 3] = (unsigned char)(hi << 4 | lo);
    }
    return 1;
}

/* The kernel's orbit is eleven segments of one colour and one of another.
 * Returns the PHYSICAL index of the odd one out, or -1 for anything else — a
 * dark ring, a frame already claimed by somebody, two lit segments. */
static int orbit_odd_one(const unsigned char f[LED_N][3])
{
    /* The ground is whichever colour two of the first three share. */
    int g = memcmp(f[0], f[1], 3) == 0 || memcmp(f[0], f[2], 3) == 0 ? 0 : 1;
    int odd = -1, count = 0;
    for (int p = 0; p < LED_N; p++)
        if (memcmp(f[p], f[g], 3) != 0) { odd = p; count++; }
    return count == 1 ? odd : -1;
}

/* Take the orbit's two colours off the ring itself, so the continuation is
 * drawn in whatever blues this board's kernel uses. */
static void orbit_learn(void)
{
    unsigned char f[LED_N][3];
    if (!frame_read(f))
        return;
    int odd = orbit_odd_one(f);
    if (odd < 0)
        return;
    memcpy(C_HEAD, f[odd], 3);
    memcpy(C_ORBIT, f[(odd + 1) % LED_N], 3);
    note("orbit colours %02x%02x%02x head %02x%02x%02x\n", C_ORBIT[0],
         C_ORBIT[1], C_ORBIT[2], C_HEAD[0], C_HEAD[1], C_HEAD[2]);
}

/* Where the kernel's orbit had got to, in logical positions, so ours can carry
 * on from there instead of jumping to the bottom; -1 when there is no orbit
 * to join, which starts at the bottom as before. */
static int orbit_head_pos(void)
{
    unsigned char f[LED_N][3];
    if (!frame_read(f))
        return -1;
    int p = orbit_odd_one(f);
    if (p < 0)
        return -1;
    return ((p - LED_BOTTOM) * LED_DIR % LED_N + LED_N) % LED_N;
}

/* Boot complete: close the ring, fill both sides from the bottom to the top,
 * take it to full and then take it away. The fade hands the LEDs back, so
 * anything shown afterwards is the firmware's to explain. */
static void anim_finale(int still)
{
    unsigned char f[LED_N][3], head[3];

    /* Settle the throb to full before the sweep begins.
     *
     * The pair has been breathing for the whole network wait, so without this
     * the first arm frame snaps it from wherever the breath happened to be
     * straight to full — a flicker if it was caught near the bottom, and pure
     * luck if it was not. Ramping from the CURRENT breath level means the
     * brightening reads as one deliberate move into the sweep whatever phase
     * it was in (Wil, 2026-09-05). */
    int lo = BREATH_PARKED
           + breath(still, BREATH_PARKED_MS) * (SUB - BREATH_PARKED) / SUB;
    for (int v = lo; v < SUB; v += 24) {
        for (int p = 0; p < LED_N; p++)
            memcpy(f[p], C_ORBIT, 3);
        blend(head, C_ORBIT, C_HEAD, v);
        memcpy(f[0], head, 3);
        memcpy(f[LED_N - 1], head, 3);
        led_write(f);
        usleep(TICK_MS * 1000);
    }

    /* Both sides, bottom to top.
     *
     * Numbering the ring 1-12 the way it physically sits: 1 is just left of 6
     * o'clock, 6 just left of 12 o'clock, 7 just right of 12 o'clock, 12 just
     * right of 6 o'clock. So there is no LED at dead bottom or dead top —
     * there is a GAP at each — and the balanced arms are the pairs either side
     * of the bottom gap: (1,12), (2,11) … meeting at the top gap between 6 and
     * 7. Zero-indexed here, so (0,11) up to (5,6).
     *
     * The progress head finishes on LED 12. This lights LED 1 alongside it
     * rather than TRAVELLING the head across the bottom gap to reach it, which
     * is what the first version did: that read as the head overshooting, and
     * started the sweep off balance (Wil, 2026-09-05).
     */
    for (int s = 1; s < LED_N / 2; s++) {
        for (int p = 0; p < LED_N; p++)
            memcpy(f[p], C_ORBIT, 3);
        /* 1 and 12 are already lit — the run ended on them — so the sweep
         * ADDS to that pair rather than starting from it: 2,11 then 3,10,
         * 4,9, 5,8 and finally 6,7 closing across 12 o'clock. */
        memcpy(f[0], C_HEAD, 3);
        memcpy(f[LED_N - 1], C_HEAD, 3);
        for (int k = 1; k <= s; k++) {
            memcpy(f[k], C_HEAD, 3);
            memcpy(f[LED_N - 1 - k], C_HEAD, 3);
        }
        led_write(f);
        usleep(70000);
    }

    for (int v = 0; v <= SUB; v += 16) {
        for (int p = 0; p < LED_N; p++)
            blend(f[p], C_HEAD, C_PEAK, v);
        led_write(f);
        usleep(12000);
    }
    for (int v = SUB; v > 0; v -= 10) {
        for (int p = 0; p < LED_N; p++)
            scale(f[p], C_PEAK, v);
        led_write(f);
        usleep(10000);
    }
    memset(f, 0, sizeof f);
    led_write(f);
}

/* The animator. Owns the ring for as long as it lives; reads the stage the
 * parent has reached and never writes it. */
/* Take the ring off the kernel, choosing WHEN rather than accepting wherever
 * the orbit happens to be.
 *
 * The animation runs until userspace stops it, so the moment is ours to pick:
 * wait for the orbit's head to reach the bottom and stop it exactly there.
 * Our head then starts where its head was, and the handover has nothing to
 * reconcile — no jump, and no winding the head round to the bottom afterwards,
 * which is what this replaces.
 *
 * It costs nothing, because it happens in the animator child while init gets
 * on with mounting /system. Bounded a little past one revolution so a ring we
 * cannot read is a plain takeover rather than a hang, and polled well inside
 * the 109ms step so the bottom is not missed.
 */
static void anim_claim(void)
{
    for (int i = 0; i < 100; i++) {
        int p = orbit_head_pos();
        /* Position 12 — the LAST segment, not the first. Taking it there means
         * our very next act is lighting position 1, which is the step the
         * orbit would have taken anyway, so the motion carries straight on
         * instead of repeating a position or starting a step late. */
        if (p < 0 || p == LED_N - 1)
            break;
        usleep(20000);
    }
    /* Best effort: if the claim fails the stock orbit keeps running, which
     * is what a missing LED driver looks like anyway. */
    int fd = led_open("boot_animation", O_WRONLY);
    if (fd >= 0) { (void)!write(fd, "0", 1); close(fd); }
    fd = led_open("led_current", O_WRONLY);
    if (fd >= 0) { (void)!write(fd, "3", 1); close(fd); }
}

/* The handover: take the lit ring away, and leave the head behind.
 *
 * We stop the kernel's animation with its head at the bottom, so at this
 * instant the ring is exactly what it has been showing all along. Fading the
 * blue out from under that head — rather than cutting to a dark ring, or
 * carrying the lit ring through — is what makes the two animations read as
 * one: nothing jumps, nothing changes colour, the ring simply clears and the
 * head is left standing where the orbit left it, about to travel.
 *
 * It also buys the contrast the progress display needs. Against a lit ring the
 * tail was two shades of blue away from the ground and did not read as a
 * progress bar at all; against a dark one it paints the orbit's own blue back
 * on as it goes.
 */
static void anim_handover(void)
{
    unsigned char f[LED_N][3];

    for (int v = SUB; v >= 0; v -= 16) {
        for (int p = 0; p < LED_N; p++)
            scale(f[p], C_ORBIT, v);
        memcpy(f[0], C_HEAD, 3);      /* the head stays, and stays put */
        led_write(f);
        usleep(TICK_MS * 1000);
    }
}

static void anim_main(void)
{
    int head_q = 0, still = 0;

    anim_claim();
    anim_handover();

    for (;;) {
        int mode = ledst->mode;

        if (mode == ANIM_OFF) {
            led_solid((const unsigned char[3]){ 0, 0, 0 });
            ledst->mode = ANIM_DONE;
            _exit(0);
        }
        if (mode == ANIM_FINISH) {
            anim_finale(still);
            ledst->mode = ANIM_DONE;
            _exit(0);
        }
        if (mode != ANIM_FAIL) {
            int was = head_q;
            head_q = head_advance(head_q, ledst->stage);
            /* Visually stationary, not arithmetically: the ease decelerates to
             * a crawl of one unit a tick, which is 1/256 of a segment and
             * changes no pixel. Treating that as movement would suppress the
             * throb for seconds while nothing appeared to happen. */
            still = (head_q - was >= SUB / 32) ? 0 : still + 1;
        }
        anim_render(head_q, still, mode == ANIM_FAIL, 1);
        usleep(TICK_MS * 1000);
    }
}

/* Sample the kernel's own animation before taking the ring away from it.
 *
 * `frame` is read/write, so the driver hands back exactly what it is
 * displaying — which turns "match the orbit's blues" from an eyeballing job
 * into two constants copied off a boot trail, and the sample interval gives
 * its direction and period as well. Costs ~400ms of a boot; compile it out
 * once the numbers above are filled in. */
static void orbit_probe(void)
{
#if ORBIT_PROBE
    for (int i = 0; i < 10; i++) {
        int fd = led_open("frame", O_RDONLY);
        if (fd < 0) {
            note("orbit probe: frame unreadable errno=%d\n", errno);
            return;
        }
        char b[LED_N * 6 + 8];
        int n = read(fd, b, sizeof b - 1);
        close(fd);
        if (n <= 0) {
            note("orbit probe: read n=%d errno=%d\n", n, errno);
            return;
        }
        b[n] = 0;
        for (int k = 0; k < n; k++)
            if (b[k] == '\n')
                b[k] = 0;
        note("orbit %d %s\n", i, b);
        usleep(40000);
    }
#endif
}

/* Start the animator. It claims the ring itself — see anim_claim. */
static void led_claim(void)
{
    main_pid = getpid();
    note("led ring at %s\n", led_dir());
    orbit_learn();
    orbit_probe();
    note("orbit head at %d\n", orbit_head_pos());

    /* The ring is NOT stopped here. anim_claim does it, in the child, once the
     * orbit reaches the bottom — so init is not held up waiting for it. */
    ledst = mmap(NULL, sizeof *ledst, PROT_READ | PROT_WRITE,
                 MAP_SHARED | MAP_ANONYMOUS, -1, 0);
    if (ledst == MAP_FAILED) {
        ledst = NULL;
        note("led: mmap failed errno=%d — no boot ring\n", errno);
        return;
    }
    ledst->stage = 0;
    ledst->mode  = ANIM_RUN;

    led_pid = fork();
    if (led_pid == 0) {
        anim_main();
        _exit(0);
    }
}

/* One more stage done. Publishing the number is the whole of it — the head
 * eases there on its own ticker. */
static void led_step(void)
{
    if (bootstep < LED_N)
        bootstep++;
    if (ledst)
        ledst->stage = bootstep;
    /* Timestamp every stage, so the trail can answer which of them actually
     * cost anything. note() rewrites a buffer that fork() has copied, so the
     * network stages — which run in a child, and are the slow ones — have to
     * go to the append-only log instead. */
    if (getpid() == main_pid)
        note("stage %d reached\n", bootstep);
    else
        netlog("stage %d reached\n", bootstep);
}

static void led_fail(void)
{
    if (ledst)
        ledst->mode = ANIM_FAIL;
}

/* Hand the ring back. Bounded: the boot is never held up by an animation. */
static void led_end(int mode)
{
    if (!ledst)
        return;
    ledst->mode = mode;
    for (int i = 0; i < 60 && ledst->mode != ANIM_DONE; i++)
        usleep(50000);
}

#define led_finish() do { if (ledst) ledst->stage = LED_N; \
                          led_end(ANIM_FINISH); } while (0)
#define led_stop()   led_end(ANIM_OFF)

/* ── Boot rollback ───────────────────────────────────────────────────────────
 *
 * A boot image that starts init but then fails to become useful is the failure
 * this recovers, and it is the one we actually hit: an image that reached the
 * USB gadget and then crash-looped, needing TWRP and physical handling.
 *
 * The mechanism is deliberately ours and not the bootloader's. biscuit has a
 * real second slot (boot_b_x, mmcblk0p11) but LK chooses between them and we
 * have not reverse-engineered how — the standing guess is three tries per slot
 * and then a soft brick, which is plausible and UNTESTED. Building on that
 * guess would risk a device that boots something we did not choose, so instead
 * init keeps its own known-good copy on /data and restores it.
 *
 * Honest about what it does NOT cover: an image that fails before init runs
 * executes none of this and still needs recovery over USB. That case is what
 * the byte-exact packer and the cache-dropped flash verification exist to make
 * rare.
 *
 * A boot is CONFIRMED when the network comes up, not when init finishes.
 * Reachability is the property that matters — a device we can reach is one we
 * can fix without touching it.
 */
/* Defined further down; declared here so the rollback can use them. */
static void note(const char *fmt, ...);
static void netlog(const char *fmt, ...);
static int  readint(const char *path);
static const char *cmdline_value(const char *cmdline, const char *key,
                                 char *out, size_t outlen);
static int  is_nand_board(void);

/* Overridable so trialcheck.c can point them at files and run off-target. */
/* boot_a_x, so emOS can reflash itself over the network. It is also the
 * recovery target, so verify any write to it by dropping caches and reading
 * BACK — a dd here can complete at page-cache speed, verify against that same
 * cache, and be lost on the next reboot. Real writes run at about 9MB/s. */
#ifndef BOOTDEV
#define BOOTDEV   "/dev/block/mmcblk0p10"
#define BOOTDEV_DYNAMIC 1
#endif
#ifndef PROCMTD
#define PROCMTD   "/proc/mtd"
#endif
#ifndef PROCCMDLINE
#define PROCCMDLINE "/proc/cmdline"
#endif
#ifndef IDME_TYPE_PATH
#define IDME_TYPE_PATH "/proc/idme/device_type_id"
#endif
#ifndef GOODIMG
#define GOODIMG   "/data/emos/boot-good.img"
#endif
#ifndef BOOTSTATE
#define BOOTSTATE "/data/emos/boot.state"
#endif
#ifndef TRIALMARK
#define TRIALMARK "/data/emos/update.pending"
#endif
#ifndef ROLLBACKREC
#define ROLLBACKREC "/data/emos/rollback.last"
#endif
#define MAX_TRIES 3
/* How long an image on trial has, from kernel start, to be confirmed. A boot
 * reaches the network in under a minute and the controller confirms seconds
 * after the firmware registers, so this is three times the worst seen. */
#define TRIAL_SECS 180

#define BOOT_IMG_MAX (64ULL * 1024ULL * 1024ULL)

static uint64_t pad2048_64(uint32_t n)
{
    return (((uint64_t)n + 2047ULL) / 2048ULL) * 2048ULL;
}

/* Parse androidboot.slot_suffix= at a token boundary: 0 for _a, 1 for _b,
 * -1 when missing or malformed. Fail closed on unknown values. */
static int cmdline_slot(const char *cmdl)
{
    char val[16];
    if (!cmdline_value(cmdl, "androidboot.slot_suffix=", val, sizeof val))
        return -1;
    if (strcmp(val, "_a") == 0)
        return 0;
    if (strcmp(val, "_b") == 0)
        return 1;
    return -1;
}

/* Read PROCCMDLINE completely (rejecting truncation) and return 0 (_a), 1 (_b),
 * or -1 on error / missing / malformed slot_suffix. */
static int read_booted_slot(void)
{
    char cmdl[4096];
    int cfd = open(PROCCMDLINE, O_RDONLY);
    if (cfd < 0)
        return -1;
    size_t off = 0;
    while (off < sizeof cmdl - 1) {
        ssize_t n = read(cfd, cmdl + off, sizeof cmdl - 1 - off);
        if (n < 0) {
            if (errno == EINTR)
                continue;
            close(cfd);
            return -1;
        }
        if (n == 0)
            break;
        off += (size_t)n;
    }
    char extra;
    ssize_t more = (off == sizeof cmdl - 1) ? read(cfd, &extra, 1) : 0;
    close(cfd);
    if (off == 0 || more > 0)
        return -1;
    cmdl[off] = 0;
    return cmdline_slot(cmdl);
}

/* Parse /proc/mtd for a partition named `name` (e.g. "boot_a" or "boot_b").
 * Writes "/dev/mtd<N>" into `dev` and optionally reports size and erasesize. */
static int mtd_find_by_name(const char *proc_mtd, const char *name,
                            char *dev, size_t devsz,
                            unsigned long *out_size,
                            unsigned long *out_erasesize)
{
    FILE *f = fopen(proc_mtd, "r");
    if (!f)
        return -1;
    char line[256];
    int found = -1;
    while (fgets(line, sizeof line, f)) {
        unsigned idx = 0;
        unsigned long sz = 0, esz = 0;
        char pname[64] = {0};
        if (sscanf(line, "mtd%u: %lx %lx \"%63[^\"]\"",
                   &idx, &sz, &esz, pname) == 4
            && strcmp(pname, name) == 0) {
            if (dev && devsz) {
                char p1[32], p2[32];
                snprintf(p1, sizeof p1, "/dev/mtd%u", idx);
                snprintf(p2, sizeof p2, "/dev/mtd/mtd%u", idx);
                snprintf(dev, devsz, "%s",
                         (access(p1, F_OK) != 0 && access(p2, F_OK) == 0) ? p2 : p1);
            }
            if (out_size)
                *out_size = sz;
            if (out_erasesize)
                *out_erasesize = esz;
            found = 0;
            break;
        }
    }
    fclose(f);
    return found;
}

/* The active boot partition path. On eMMC boards (or when a host test overrides
 * BOOTDEV), returns BOOTDEV directly. On SLC NAND boards (crumpet),
 * resolves "boot_a" or "boot_b" from /proc/cmdline + /proc/mtd dynamically and
 * fails closed ("") if either cannot be read — never falling back to eMMC. */
static const char *boot_dev_path(void)
{
#ifdef BOOTDEV_DYNAMIC
    if (is_nand_board()) {
        static char resolved[32];
        if (resolved[0])
            return resolved;
        int slot = read_booted_slot();
        if (slot < 0)
            return "";
        const char *target = slot == 1 ? "boot_b" : "boot_a";
        if (mtd_find_by_name(PROCMTD, target, resolved, sizeof resolved,
                             NULL, NULL) == 0)
            return resolved;
        return "";
    }
#endif
    return BOOTDEV;
}

/* Classify `fd`:
 *   1  valid Linux MTD device with sane geometry (`mi` populated)
 *   0  regular file or block device (non-MTD)
 *  -1  error (fstat failed, char device whose MEMGETINFO failed, or invalid
 *      MTD geometry) — callers MUST fail closed, never downgrade to raw I/O. */
static int fd_is_mtd(int fd, struct mtd_info_user *mi)
{
    struct stat st;
    if (fstat(fd, &st) != 0)
        return -1;
    memset(mi, 0, sizeof *mi);
    if (MTD_IOCTL(fd, MEMGETINFO, mi) == 0) {
        if (mi->size > 0 && mi->erasesize > 0 && mi->writesize > 0
            && (mi->erasesize % mi->writesize) == 0
            && mi->erasesize <= 1048576u)
            return 1;
        return -1;
    }
    if (S_ISREG(st.st_mode) || S_ISBLK(st.st_mode))
        return 0;
    return -1;
}

/* Read `len` logical bytes from `fd` starting at `logical_off`, skipping any
 * bad eraseblocks when `fd` is a raw MTD device and verifying no uncorrectable
 * ECC errors occurred. Returns `len` or -1. */
static ssize_t boot_pread_fd(int fd, off_t logical_off, void *buf, size_t len)
{
    if (logical_off < 0)
        return -1;
    struct mtd_info_user mi;
    int mtd = fd_is_mtd(fd, &mi);
    if (mtd < 0)
        return -1;
    if (mtd == 0) {
        size_t done = 0;
        while (done < len) {
            ssize_t n = pread(fd, (char *)buf + done, len - done,
                              logical_off + (off_t)done);
            if (n <= 0) {
                if (n < 0 && errno == EINTR)
                    continue;
                return -1;
            }
            done += (size_t)n;
        }
        return (ssize_t)done;
    }
    unsigned long long req_start = (unsigned long long)logical_off;
    if (req_start > UINT64_MAX - len)
        return -1;
    unsigned long long req_end = req_start + len;
    struct mtd_ecc_stats ecc_before, ecc_after;
    int have_ecc = (MTD_IOCTL(fd, ECCGETSTATS, &ecc_before) == 0);
    unsigned long long log_pos = 0;
    size_t copied = 0;
    for (unsigned long long phys = 0;
         phys < mi.size && copied < len;
         phys += mi.erasesize) {
        loff_t bb = (loff_t)phys;
        int bad = MTD_IOCTL(fd, MEMGETBADBLOCK, &bb);
        if (bad < 0)
            return -1;
        if (bad > 0)
            continue;
        unsigned long long blk_end = log_pos + mi.erasesize;
        if (blk_end > req_start && log_pos < req_end) {
            unsigned long long ov_start = req_start > log_pos ? req_start : log_pos;
            unsigned long long ov_end = req_end < blk_end ? req_end : blk_end;
            size_t chunk = (size_t)(ov_end - ov_start);
            off_t p_off = (off_t)(phys + (ov_start - log_pos));
            size_t dst_off = (size_t)(ov_start - req_start);
            size_t got = 0;
            while (got < chunk) {
                ssize_t n = pread(fd, (char *)buf + dst_off + got,
                                  chunk - got, p_off + (off_t)got);
                if (n <= 0) {
                    if (n < 0 && errno == EINTR)
                        continue;
                    return -1;
                }
                got += (size_t)n;
            }
            copied += chunk;
        }
        log_pos = blk_end;
    }
    if (copied != len)
        return -1;
    if (have_ecc && (MTD_IOCTL(fd, ECCGETSTATS, &ecc_after) != 0
                     || ecc_after.failed > ecc_before.failed))
        return -1;
    return (ssize_t)copied;
}

static int write_all(int fd, const void *buf, size_t len)
{
    size_t done = 0;
    while (done < len) {
        ssize_t n = write(fd, (const char *)buf + done, len - done);
        if (n <= 0) {
            if (n < 0 && errno == EINTR)
                continue;
            return -1;
        }
        done += (size_t)n;
    }
    return 0;
}

/* Copy `len` logical bytes from `in` (starting at `logical_off`, bad-block-safe
 * on MTD) to `out`. */
static int boot_copy_to_fd(int in, int out, off_t logical_off, long len)
{
    char b[65536];
    long done = 0;
    while (done < len) {
        size_t want = (size_t)(len - done < (long)sizeof b
                               ? len - done : (long)sizeof b);
        if (boot_pread_fd(in, logical_off + (off_t)done, b, want) != (ssize_t)want)
            return -1;
        if (write_all(out, b, want) != 0)
            return -1;
        done += (long)want;
    }
    return 0;
}

/* Length of the Android boot image on the partition, from its own header, so
 * only the image is copied rather than the whole 16MB partition. Uses checked
 * 64-bit arithmetic and rejects empty kernels or implausible sizes. */
static long boot_image_len(int fd)
{
    unsigned char h[64];
    if (boot_pread_fd(fd, 0, h, sizeof h) != (ssize_t)sizeof h)
        return -1;
    if (memcmp(h, "ANDROID!", 8) != 0)
        return -1;
    uint32_t ksz, rsz, ssz, ps;
    memcpy(&ksz, h + 8,  4);
    memcpy(&rsz, h + 16, 4);
    memcpy(&ssz, h + 24, 4);
    memcpy(&ps,  h + 36, 4);
    if (ps != 2048u || ksz == 0)
        return -1;
    uint64_t total = (uint64_t)ps + pad2048_64(ksz)
                   + pad2048_64(rsz) + pad2048_64(ssz);
    if (total < 2048ULL || total > BOOT_IMG_MAX)
        return -1;
    return (long)total;
}

static int copy_range(int in, int out, long len)
{
    char b[65536];
    long done = 0;
    while (done < len) {
        long want = len - done < (long)sizeof b ? len - done : (long)sizeof b;
        ssize_t n = read(in, b, want);
        if (n <= 0)
            return -1;
        if (write_all(out, b, (size_t)n) != 0)
            return -1;
        done += n;
    }
    return 0;
}

/* Write `len` bytes from `in_fd` (starting at offset 0) to `out_fd`.
 * On eMMC/regular files this is a plain write + fsync. On raw SLC NAND MTD it
 * verifies good-block capacity before erasing anything, skips bad eraseblocks,
 * erases each block with MEMERASE, writes NAND-page-aligned chunks padded with
 * 0xFF, and verifies every written eraseblock on immediate readback. */
static int boot_write_from_fd(int out_fd, int in_fd, long len)
{
    if (len <= 0)
        return -1;
    struct mtd_info_user mi;
    int mtd = fd_is_mtd(out_fd, &mi);
    if (mtd < 0)
        return -1;
    if (mtd == 0) {
        if (lseek(in_fd, 0, SEEK_SET) != 0 || lseek(out_fd, 0, SEEK_SET) != 0)
            return -1;
        if (copy_range(in_fd, out_fd, len) != 0)
            return -1;
        if (fsync(out_fd) != 0)
            return -1;
        return 0;
    }

    unsigned long long good_bytes = 0;
    for (unsigned long long phys = 0; phys < mi.size; phys += mi.erasesize) {
        loff_t bb = (loff_t)phys;
        int bad = MTD_IOCTL(out_fd, MEMGETBADBLOCK, &bb);
        if (bad < 0)
            return -1;
        if (bad == 0)
            good_bytes += mi.erasesize;
    }
    if (good_bytes < (unsigned long long)len)
        return -1;

    unsigned char *wbuf = malloc(mi.erasesize);
    unsigned char *rbuf = malloc(mi.erasesize);
    if (!wbuf || !rbuf) {
        free(wbuf);
        free(rbuf);
        return -1;
    }

    int rc = 0;
    long done = 0;
    for (unsigned long long phys = 0;
         done < len && phys < mi.size;
         phys += mi.erasesize) {
        loff_t bb = (loff_t)phys;
        int bad = MTD_IOCTL(out_fd, MEMGETBADBLOCK, &bb);
        if (bad < 0) { rc = -1; break; }
        if (bad > 0)
            continue;

        size_t want = (size_t)(len - done < (long)mi.erasesize
                               ? len - done : (long)mi.erasesize);
        memset(wbuf, 0xff, mi.erasesize);
        size_t got = 0;
        while (got < want) {
            ssize_t n = pread(in_fd, wbuf + got, want - got,
                              (off_t)(done + (long)got));
            if (n <= 0) {
                if (n < 0 && errno == EINTR)
                    continue;
                rc = -1;
                break;
            }
            got += (size_t)n;
        }
        if (rc != 0)
            break;

        size_t wlen = ((want + mi.writesize - 1u) / mi.writesize) * mi.writesize;
        struct erase_info_user ei;
        ei.start = (uint32_t)phys;
        ei.length = mi.erasesize;
        if (MTD_IOCTL(out_fd, MEMERASE, &ei) != 0) { rc = -1; break; }

        for (size_t off = 0; off < wlen; off += mi.writesize) {
            if (MTD_PWRITE(out_fd, wbuf + off, mi.writesize,
                           (off_t)(phys + off)) != (ssize_t)mi.writesize) {
                rc = -1;
                break;
            }
        }
        if (rc != 0)
            break;

        struct mtd_ecc_stats ecc_before, ecc_after;
        int have_ecc = (MTD_IOCTL(out_fd, ECCGETSTATS, &ecc_before) == 0);
        size_t vgot = 0;
        while (vgot < wlen) {
            ssize_t n = pread(out_fd, rbuf + vgot, wlen - vgot,
                              (off_t)(phys + vgot));
            if (n <= 0) {
                if (n < 0 && errno == EINTR)
                    continue;
                rc = -1;
                break;
            }
            vgot += (size_t)n;
        }
        if (rc != 0 || memcmp(rbuf, wbuf, wlen) != 0
            || (have_ecc && (MTD_IOCTL(out_fd, ECCGETSTATS, &ecc_after) != 0
                             || ecc_after.failed > ecc_before.failed))) {
            rc = -1;
            break;
        }
        done += (long)want;
    }

    free(wbuf);
    free(rbuf);
    return (rc == 0 && done == len) ? 0 : -1;
}

static int read_state(void)
{
    return readint(BOOTSTATE);
}

static void write_state(int n)
{
    /* This is the trial counter: if it does not advance, a bad image is
     * never rolled back, so a failure goes in the trail rather than nowhere. */
    int fd = open(BOOTSTATE, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd < 0) {
        note("boot.state open errno=%d\n", errno);
        return;
    }
    char b[16];
    int k = snprintf(b, sizeof b, "%d\n", n);
    ssize_t w = write(fd, b, k);
    if (w != k)
        note("boot.state write n=%d of %d errno=%d\n", (int)w, k,
             w < 0 ? errno : 0);
    fsync(fd);
    close(fd);
}

/* Reboot into a named boot mode — "recovery" gets you TWRP.
 *
 * This is the whole of what `adb reboot recovery` does: one syscall carrying a
 * mode string, which MediaTek's restart handler turns into the value LK reads
 * on the next boot. No property service, no ueventd, no by-name symlinks, no
 * BCB write into the misc partition.
 *
 * It has to be done here because **Amazon's /system/bin/reboot cannot reboot an
 * emOS device at all** — not merely for recovery, but with no argument either.
 * It reaches Android's property service over /dev/socket/property_service,
 * which nothing here runs, so every mode fails with ENOENT. That is a confusing
 * error to meet at a console, because it names a missing file and the file it
 * means is a socket that was never going to exist. Measured on hardware
 * 2026-09-10, along with the confirmation that the kernel accepts the string
 * and LK acts on it.
 *
 * bionic's reboot(2) wrapper takes no argument, so it cannot express a mode.
 * The raw syscall can, which is why this is syscall() rather than reboot().
 *
 * Returns only when the kernel refused; there is nothing useful to do then but
 * say so, since the caller is a person at a serial console.
 */
static int reboot_into(const char *mode)
{
    sync();
    sync();
    syscall(__NR_reboot, LINUX_REBOOT_MAGIC1, LINUX_REBOOT_MAGIC2,
            LINUX_REBOOT_CMD_RESTART2, mode);
    return -1;
}

/* The id in a boot image's header, as 40 hex digits. -1 if `path` does not
 * hold a boot image. */
static int image_id_hex(const char *path, char hex[41])
{
    unsigned char id[20];
    int fd = open(path, O_RDONLY);
    if (fd < 0)
        return -1;
    long len = boot_image_len(fd);
    ssize_t n = len > 0 ? boot_pread_fd(fd, 576, id, sizeof id) : -1;
    close(fd);
    if (n != (ssize_t)sizeof id)
        return -1;
    for (int i = 0; i < 20; i++)
        snprintf(hex + 2 * i, 3, "%02x", id[i]);
    return 0;
}

/* Say that a rollback happened, for whoever asks later.
 *
 * The restore removes the trial mark and leaves the device looking as it did
 * before the update, so without this the controller can only infer a rollback
 * from the image an update left on /data — and a rollback that was not an
 * update at all leaves nothing. Found on the first forced rollback, C95,
 * 2026-10-02.
 *
 * `from` is the image that failed and `to` the one restored, by header id;
 * "unknown" when one cannot be read. Equal ids mean the same image was
 * rewritten: three unconfirmed boots with no update involved. No timestamp:
 * this runs before the network, and the clock has not been set.
 *
 * Called BEFORE the partition is overwritten, since `from` is read off it.
 * The controller reads the record on connect and removes it
 * (controller/em_emos_update.py); trialcheck.c pins the format.
 */
static int restore_failed;

/* Record that a rollback succeeded, using the `from` and `to` image ids
 * captured before the partition was overwritten. */
static void write_rollback_record_ids(const char *from, const char *to, int tries)
{
    char b[160];
    int k = snprintf(b, sizeof b, "from=%s\nto=%s\ntries=%d\n", from, to, tries);
    int fd = open(ROLLBACKREC, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd < 0)
        return;
    if (write(fd, b, k) != k)
        note("rollback record short write\n");
    fsync(fd);
    close(fd);
}

/* Kept for trialcheck.c compatibility: captures ids and writes record. */
__attribute__((unused))
static void write_rollback_record(int tries)
{
    char from[41] = "unknown", to[41] = "unknown";
    image_id_hex(boot_dev_path(), from);
    image_id_hex(GOODIMG, to);
    write_rollback_record_ids(from, to, tries);
}

/* Write the known-good image back over the boot partition and reboot into it. */
enum bcb_op { BCB_STATUS, BCB_ACTIVATE, BCB_SUCCESS, BCB_UNCONFIRM };
static int bcb_exec(enum bcb_op op, int slot_idx, int quiet);

static void restore_good(int tries)
{
    int in = open(GOODIMG, O_RDONLY);
    if (in < 0)
        return;
    struct stat st;
    if (fstat(in, &st) != 0 || st.st_size < 4096
        || boot_image_len(in) != st.st_size) {
        close(in);
        return;
    }
    const char *bdev = boot_dev_path();
    if (!bdev || !bdev[0]) {
        close(in);
        restore_failed = 1;
        return;
    }
    char from[41] = "unknown", to[41] = "unknown";
    image_id_hex(bdev, from);
    image_id_hex(GOODIMG, to);
    if (is_nand_board()) {
        /* If flash already matches boot-good.img (e.g. WiFi down for 3 boots),
         * never erase NAND just to rewrite identical bytes. */
        if (strcmp(from, "unknown") != 0 && strcmp(from, to) == 0) {
            close(in);
            note("rollback skipped on NAND: %s already matches GOODIMG (%s)\n",
                 bdev, from);
            return;
        }
        /* Clear the BCB successful bit BEFORE erasing NAND so power loss mid-
         * erase still falls back to Mode-3 after preloader retries expire. */
        int slot = read_booted_slot();
        if (slot < 0 || bcb_exec(BCB_UNCONFIRM, slot, 1) != 0) {
            close(in);
            restore_failed = 1;
            note("rollback refused on NAND: could not unconfirm BCB slot %d\n", slot);
            return;
        }
    }
    int out = open(bdev, O_RDWR);
    if (!is_nand_board() && out < 0)
        out = open(bdev, O_WRONLY);
    if (out < 0) {
        close(in);
        restore_failed = 1;
        return;
    }
    int rc = boot_write_from_fd(out, in, st.st_size);
    close(out);
    close(in);
    note("rollback restored dev=%s rc=%d bytes=%ld\n",
         bdev, rc, (long)st.st_size);
    if (rc != 0) {
        restore_failed = 1;
        return;
    }
    write_rollback_record_ids(from, to, tries);
    unlink(TRIALMARK);                       /* the image it named is gone */
    led_stop();                              /* the animator owns the ring */
    led_solid(C_AMBER);                      /* amber: rolling back */
    write_state(0);
    sync();
    sleep(2);
    reboot(RB_AUTOBOOT);
}

/* Keep the running image as the fallback, once it has proved itself. Only on
 * change, so an unchanged image costs no writes at all. */
static void promote_good(void)
{
    if (restore_failed) {
        netlog("rollback: refusing to promote GOODIMG after failed restore\n");
        return;
    }
    const char *bdev = boot_dev_path();
    if (!bdev || !bdev[0])
        return;
    int in = open(bdev, O_RDONLY);
    if (in < 0)
        return;
    long len = boot_image_len(in);
    if (len <= 0) { close(in); return; }

    /* Compare by the boot header's SHA1 image id, not by size: every emOS
     * image built so far is byte-for-byte the same LENGTH, so a size check
     * would never promote a new one and the fallback would stay pinned to the
     * first image ever confirmed. The id is a digest over kernel and ramdisk,
     * so it changes exactly when the image does. It sits after the magic, the
     * ten header words, the 16-byte product name and the 512-byte cmdline. */
    unsigned char id_dev[32], id_good[32];
    if (boot_pread_fd(in, 576, id_dev, sizeof id_dev) == (ssize_t)sizeof id_dev) {
        int g = open(GOODIMG, O_RDONLY);
        if (g >= 0) {
            ssize_t n = pread(g, id_good, sizeof id_good, 576);
            close(g);
            if (n == (ssize_t)sizeof id_good &&
                memcmp(id_dev, id_good, sizeof id_dev) == 0) {
                close(in);
                return;                          /* already the known-good one */
            }
        }
    }
    int out = open(GOODIMG ".new", O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (out < 0) { close(in); return; }
    int rc = boot_copy_to_fd(in, out, 0, len);
    if (rc == 0 && fsync(out) != 0)
        rc = -1;
    if (close(out) != 0)
        rc = -1;
    close(in);
    if (rc == 0 && rename(GOODIMG ".new", GOODIMG) != 0)
        rc = -1;
    if (rc != 0)
        unlink(GOODIMG ".new");
    netlog("rollback promoted dev=%s rc=%d bytes=%ld\n", bdev, rc, len);
}

/* ── An image on trial ───────────────────────────────────────────────────────
 *
 * An update over the network (controller/em_emos_update.py) has nobody at the
 * device, so the two gaps in the rollback above stop being acceptable: it
 * counts boots, and an image with broken WiFi never reboots to be counted; and
 * it confirms at network-up, which promotes an image that gets an address and
 * cannot run the firmware. Either leaves a device that needs a cable.
 *
 * So the controller writes TRIALMARK before it flashes, naming the new image
 * by its header id, and removes it once the device has re-registered on that
 * image. While the mark names the RUNNING image, this boot is a trial: it is
 * not confirmed at network-up, and PID 1 reboots at TRIAL_SECS if the mark is
 * still there. MAX_TRIES of those and the ordinary rollback restores the
 * known-good image.
 *
 * A mark naming any other image is left over — the flash never happened, or a
 * rollback already undid it — and is removed, so it cannot put a later boot on
 * trial. Anything unreadable is treated the same way: without a usable mark
 * this is the rollback above, unchanged.
 *
 * The first line is the id as 40 lowercase hex digits. The controller keeps
 * its own notes on later lines; nothing here reads them.
 */
enum { TRIAL_NONE, TRIAL_ACTIVE, TRIAL_STALE };

/* The boot image id of whatever is on the boot partition, as hex. */
static int boot_image_id_hex(char hex[41])
{
    return image_id_hex(boot_dev_path(), hex);
}

static int trial_state(void)
{
    char mark[48] = {0}, dev[41];
    int fd = open(TRIALMARK, O_RDONLY);
    if (fd < 0)
        return TRIAL_NONE;
    ssize_t n = read(fd, mark, sizeof mark - 1);
    close(fd);

    int ok = n >= 40;
    for (int i = 0; ok && i < 40; i++)
        ok = (mark[i] >= '0' && mark[i] <= '9') ||
             (mark[i] >= 'a' && mark[i] <= 'f');
    /* Exactly forty: a longer run of hex is some other digest. */
    if (ok && n > 40 && mark[40] != '\n' && mark[40] != '\r')
        ok = 0;
    if (ok && boot_image_id_hex(dev) == 0 && !memcmp(mark, dev, 40))
        return TRIAL_ACTIVE;
    unlink(TRIALMARK);
    return TRIAL_STALE;
}

/* Set by PID 1 before it forks the services, so the network child inherits
 * it. Whether the trial is still OPEN is always asked of the file. */
static int on_trial;
/* PID 1 only: reboot at TRIAL_SECS if the mark is still there. */
static int trial_armed;

static int trial_pending(void)
{
    return on_trial && access(TRIALMARK, F_OK) == 0;
}

static char trail[3072];
static size_t trail_len;

static int write_at(off_t off, const char *buf, size_t n)
{
    if (is_nand_board())
        return -1;
    int fd = open(CACHE, O_WRONLY);
    if (fd < 0)
        return -1;
    ssize_t w = pwrite(fd, buf, n, off);
    fsync(fd);
    close(fd);
    return w == (ssize_t)n ? 0 : -1;
}

/* Milliseconds since the kernel started. CLOCK_MONOTONIC begins at boot, so
 * this covers the kernel's own time as well as ours and needs nothing set up.
 * It is not for the clock — it is for knowing which stages actually cost
 * anything, which the trail could not answer until now. */
static long mono_ms(void)
{
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0)
        return 0;
    return ts.tv_sec * 1000L + ts.tv_nsec / 1000000L;
}

/* The trail file, open from /data's mount to the shutdown. Kept at its full
 * size so that each line is one pwrite and an fdatasync with no change of
 * size: one data block per line, no journal commit, which matters to an eMMC
 * that cannot be replaced. */
static int trail_fd = -1;

static void note(const char *fmt, ...)
{
    char line[256];
    int p = snprintf(line, sizeof line, "[%7ld] ", mono_ms());
    if (p < 0 || p >= (int)sizeof line)
        p = 0;
    va_list ap;
    va_start(ap, fmt);
    int n = vsnprintf(line + p, sizeof line - p, fmt, ap);
    va_end(ap);
    if (n < 0)
        return;
    n += p;
    if (n > (int)sizeof line - 1)
        n = sizeof line - 1;
    /* Full: nothing new to write, so nothing is written. */
    if (trail_len + n + 1 >= sizeof trail)
        return;
    size_t off = trail_len;
    memcpy(trail + trail_len, line, n);
    trail_len += n;
    trail[trail_len] = 0;

    /* The raw 1024 is zeroed by the first line of each boot, so a shorter
     * trail never leaves an earlier boot's tail to be misread; after that each
     * line is written at its own offset until the 1024 is full. */
    static int raw_fresh;
    if (!raw_fresh) {
        char raw[TRAIL_RAW] = { 0 };
        memcpy(raw, trail, trail_len < TRAIL_RAW ? trail_len : TRAIL_RAW);
        write_at(0, raw, sizeof raw);
        raw_fresh = 1;
    } else if (off < TRAIL_RAW) {
        write_at(off, line, off + n <= TRAIL_RAW ? (size_t)n : TRAIL_RAW - off);
    }
    if (trail_fd >= 0) {
        if (pwrite(trail_fd, line, n, off) == n)
            fdatasync(trail_fd);
    }
    /* Mirror boot trail lines to /dev/kmsg so serial/UART consoles see every
     * stage in real time during bring-up and diagnosis. Best-effort only. */
    {
        int kfd = open("/dev/kmsg", O_WRONLY | O_NONBLOCK | O_CLOEXEC);
        if (kfd >= 0) {
            dprintf(kfd, "emos: %.*s", n, line);
            close(kfd);
        }
    }
}

/* Called once /data is mounted. The file is opened without O_TRUNC and
 * rewritten whole at its fixed size, so after the first boot it keeps the
 * blocks it already has. */
static void trail_open(void)
{
    mkdir("/data/emos", 0755);
    int fd = open(TRAILFILE, O_RDWR | O_CREAT | O_CLOEXEC, 0644);
    if (fd < 0)
        return;
    if (pwrite(fd, trail, sizeof trail, 0) != (ssize_t)sizeof trail) {
        close(fd);
        return;
    }
    fsync(fd);
    trail_fd = fd;
}

static int wr(const char *path, const char *val)
{
    int fd = open(path, O_WRONLY);
    if (fd < 0)
        return -1;
    ssize_t n = write(fd, val, strlen(val));
    close(fd);
    return n > 0 ? 0 : -1;
}

/* ── Which /system this image was built against ───────────────────────────
 *
 * `emos.system=` is stamped onto the cmdline by the packer at BUILD time and
 * names the partition holding the FireOS userspace this image was built from.
 *
 * It is a build-time fact on purpose. emOS carries Amazon's kernel and its own
 * ramdisk, and nothing else: bionic, the linker, tinyalsa, /system/bin/sh and
 * the WiFi firmware all come from /system at runtime, which is 768MB of
 * Amazon's code we neither ship nor could. So an image is a PAIR -- a kernel
 * and the system it was taken beside -- and the pairing has to travel with the
 * image rather than be guessed at each boot.
 *
 * Do NOT derive this from the boot slot. Once emOS is installed beside a
 * preserved stock image the two are DELIBERATELY different: stock keeps its
 * slot, emOS goes in the other, and the bootloader is pointed at emOS. The
 * slot says where these bytes live; it says nothing about which userspace they
 * were built against.
 *
 * Absent means an image built before this existed: fall back to p13, which is
 * what those images hardcoded, so they keep booting exactly as they did.
 */
#define SYSTEM_PART_DEFAULT 13

/* The value of `key` on the cmdline, copied into `out`. NULL when absent.
 *
 * Matched at a TOKEN BOUNDARY, unlike the strstr() below: a bare substring
 * search for "emos.system=" is also satisfied by "xemos.system=", and the
 * value it would then return belongs to a parameter we know nothing about.
 * Mounting the wrong partition on the strength of that is not a failure
 * anybody could read off the symptom.
 */
static const char *cmdline_value(const char *cmdline, const char *key,
                                 char *out, size_t outlen)
{
    size_t klen = strlen(key);
    for (const char *p = cmdline; *p; ) {
        while (*p == ' ' || *p == '\t' || *p == '\n')
            p++;
        if (!*p)
            break;
        const char *end = p;
        while (*end && *end != ' ' && *end != '\t' && *end != '\n')
            end++;
        if ((size_t)(end - p) > klen && !strncmp(p, key, klen)) {
            size_t vlen = (size_t)(end - p) - klen;
            if (vlen >= outlen)
                return NULL;              /* too long to be one of ours */
            memcpy(out, p + klen, vlen);
            out[vlen] = 0;
            return out;
        }
        p = end;
    }
    return NULL;
}

/* The mmcblk0 partition minor named by emos.system=, or SYSTEM_PART_DEFAULT.
 *
 * The value is a full device path rather than a bare number so it reads as
 * what it is in a header dump and in /proc/cmdline -- this is the one field
 * somebody supporting a device will be asked to read out loud.
 *
 * Anything that is not exactly /dev/block/mmcblk0p<N> falls back rather than
 * being interpreted generously. A stamp we do not recognise means the image
 * was built by something we do not know, and guessing at its intent is how a
 * wrong partition gets mounted and reported as a healthy boot.
 */
static int cmdline_system_part(const char *cmdline)
{
    char val[64];
    if (!cmdline_value(cmdline, "emos.system=", val, sizeof val))
        return SYSTEM_PART_DEFAULT;

    static const char pfx[] = "/dev/block/mmcblk0p";
    size_t plen = sizeof pfx - 1;
    if (strncmp(val, pfx, plen))
        return SYSTEM_PART_DEFAULT;

    const char *d = val + plen;
    if (!*d)
        return SYSTEM_PART_DEFAULT;
    int n = 0;
    for (; *d; d++) {
        if (*d < '0' || *d > '9')
            return SYSTEM_PART_DEFAULT;
        n = n * 10 + (*d - '0');
        if (n > 127)                      /* minor 0 is the whole device */
            return SYSTEM_PART_DEFAULT;
    }
    return n > 0 ? n : SYSTEM_PART_DEFAULT;
}

/* Copy a serial out of `raw` into `out`, trimmed and validated.
 *
 * Stops at the first space, newline or NUL, and REJECTS anything that is not
 * printable ASCII by returning an empty string. The serial is the identity the
 * whole fleet is keyed on, so a plausible but corrupt one is worse than none —
 * "unknown" at least says it does not know, while a mangled value quietly
 * becomes a second device.
 *
 * Returns 1 when it wrote a usable serial, 0 otherwise.
 */
static int serial_copy(const char *raw, char *out, size_t outsz)
{
    size_t i = 0;
    out[0] = 0;
    if (!raw)
        return 0;
    while (raw[i] && raw[i] != ' ' && raw[i] != '\n' && raw[i] != '\r'
           && i < outsz - 1) {
        /* Clear on rejection. Leaving the bytes copied so far would hand the
         * caller a truncated serial, or -- if its buffer is stack memory a
         * previous call used -- a stale one that looks entirely valid. Caught
         * exactly that way by serialcheck.c. */
        if (raw[i] < 0x21 || raw[i] > 0x7e) {
            out[0] = 0;
            return 0;
        }
        out[i] = raw[i];
        i++;
    }
    out[i] = 0;
    return i > 0;
}

/* Find androidboot.serialno= on a kernel cmdline. Empty if it is not there.
 *
 * The key must start the line or follow a space, so a longer argument merely
 * ENDING in ours cannot answer -- the same match rule cmdline_system_part()
 * applies to emos.system=.
 */
static int serial_from_cmdline(const char *line, char *out, size_t outsz)
{
    const char *key = "androidboot.serialno=";
    const char *p = line;
    out[0] = 0;
    if (!line)
        return 0;
    while ((p = strstr(p, key))) {
        if (p == line || p[-1] == ' ')
            return serial_copy(p + strlen(key), out, outsz);
        p += strlen(key);
    }
    return 0;
}

/* The device's serial.
 *
 * TWO sources, and idme leads because the cmdline is not reliably there to be
 * read. /proc/idme/serial is Amazon's ID Manager, exported by their kernel
 * driver and world-readable — the hardware value, needing no property service
 * and no bootloader argument. Verified 2026-09-15 on a v1 (FireOS 5, matching
 * getprop exactly) and a v2 (FireOS 6, in recovery).
 *
 * The cmdline stays as a fallback, and it is the one that failed: on FireOS 6
 * the kernel is 32-bit, so COMMAND_LINE_SIZE is 1024, and our image cmdline is
 * 385 bytes against stock's 70. That pushes androidboot.serialno — near the end
 * of what LK appends — to byte 1040, where it is truncated away before the
 * kernel sees it. The parse was always correct; there was nothing to find.
 * Measured on the spare, 2026-09-15.
 *
 * Returns a pointer to a static buffer, empty if neither source answered.
 * Callers must treat empty as "unknown" and carry on — nothing here is worth
 * failing a boot over.
 */
static const char *serialno(void)
{
    static char buf[64];
    static int done;
    if (done)
        return buf;
    done = 1;

    char raw[2048];
    int fd = open("/proc/idme/serial", O_RDONLY);
    if (fd >= 0) {
        ssize_t n = read(fd, raw, sizeof raw - 1);
        close(fd);
        if (n > 0) {
            raw[n] = 0;
            if (serial_copy(raw, buf, sizeof buf))
                return buf;
        }
    }

    fd = open("/proc/cmdline", O_RDONLY);
    if (fd < 0)
        return buf;
    ssize_t n = read(fd, raw, sizeof raw - 1);
    close(fd);
    if (n <= 0)
        return buf;
    raw[n] = 0;
    serial_from_cmdline(raw, buf, sizeof buf);
    return buf;
}

/* Which board this is: Amazon's idme product id, the identity the firmware
 * uses too (device/pkg/board), because the device tree reads MT8163 on every
 * product. Matched exactly, with serial_copy's rules for idme's trailing NUL.
 * Anything else is biscuit, which every emOS image before radar assumed. */
#define RADAR_TYPE_ID    "A7WXQPH584YP"
#define DONUT_TYPE_ID    "A32DOYMUN6DTXA"
#define CRUMPET_TYPE_ID  "A1RABVCI4QCIKC"

enum board { BOARD_BISCUIT, BOARD_RADAR, BOARD_DONUT, BOARD_CRUMPET };

static int idme_type_is(const char *raw, const char *id)
{
    char got[32];
    return serial_copy(raw, got, sizeof got) && strcmp(got, id) == 0;
}

static enum board board_of(const char *raw)
{
    if (idme_type_is(raw, RADAR_TYPE_ID))
        return BOARD_RADAR;
    if (idme_type_is(raw, DONUT_TYPE_ID))
        return BOARD_DONUT;
    if (idme_type_is(raw, CRUMPET_TYPE_ID))
        return BOARD_CRUMPET;
    return BOARD_BISCUIT;
}

static enum board board(void);

/* Echo Dot 3rd gen family (MT8167 + MT7668 SDIO WiFi/BT). */
static int is_dot3_board(void)
{
    enum board b = board();
    return b == BOARD_DONUT || b == BOARD_CRUMPET;
}

/* SLC NAND boards with UBI/SquashFS /system and UBIFS /data (no mmcblk0). */
static int is_nand_board(void)
{
    enum board b = board();
    return b == BOARD_CRUMPET;
}

static enum board board(void)
{
    static int known;
    static enum board b;
    if (known)
        return b;
    known = 1;
    char raw[64];
    int fd = open(IDME_TYPE_PATH, O_RDONLY);
    if (fd < 0)
        return b;
    ssize_t n = read(fd, raw, sizeof raw - 1);
    close(fd);
    if (n <= 0)
        return b;
    raw[n] = 0;
    b = board_of(raw);
    return b;
}

static void usbwr(const char *leaf, const char *val)
{
    char p[256];
    snprintf(p, sizeof p, USBDIR "/%s", leaf);
    int r = wr(p, val);
    note("usb %s=%s rc=%d errno=%d\n", leaf, val, r, r ? errno : 0);
}

/* The network log lives in RAM, not on the eMMC.
 *
 * It was on /data, appended with no bound — and it is not only netlog()'s own
 * lines: spawn() points every child's stdout and stderr here, so wmt_loader,
 * wpa_supplicant, dhcpcd, ntpd and the five-second wpa_cli nudge all write to
 * it. A device that cannot join its network — wrong password, AP replaced,
 * moved house — therefore wrote to flash every five seconds for ever, in
 * exactly the failure state where nobody is watching. Measured 2026-09-06 on a
 * device stuck at stage 11.
 *
 * /run is a 4MB tmpfs mounted for precisely this ("routine logging never
 * touches the eMMC", below). The cost is that the log does not survive a
 * reboot, which is the right trade: it answers "why is the network not up
 * NOW", read over the console while the device is still running, and a crash
 * that spans a reboot is what the last_kmsg copies are for.
 *
 * Capped and rotated, because filling a tmpfs is its own failure. */
#define NETLOG     "/run/net.log"
#define NETLOG_CAP (128 * 1024)

/* The WiFi stage runs in a forked child, so it must NOT use note(): fork copies
 * the trail buffer, and both halves would then pwrite divergent contents to the
 * same offset on the cache partition. /data is mounted by the time this runs. */
/* Open the network log for append, rotating first if it has outgrown the cap.
 *
 * One generation, so the worst case is two caps plus whatever a long-lived
 * child keeps writing through an fd it opened before the rotation — ordinary
 * log-rotation behaviour, and bounded in practice because the daemons here
 * write on state changes rather than continuously. */
static int netlog_open(void)
{
    struct stat st;
    if (stat(NETLOG, &st) == 0 && st.st_size >= NETLOG_CAP)
        rename(NETLOG, NETLOG ".1");
    return open(NETLOG, O_WRONLY | O_CREAT | O_APPEND, 0644);
}

static void netlog(const char *fmt, ...)
{
    char line[256];
    int p = snprintf(line, sizeof line, "[%7ld] ", mono_ms());
    if (p < 0 || p >= (int)sizeof line)
        p = 0;
    va_list ap;
    va_start(ap, fmt);
    int n = vsnprintf(line + p, sizeof line - p, fmt, ap);
    va_end(ap);
    if (n <= 0)
        return;
    n += p;
    int fd = netlog_open();
    if (fd < 0)
        return;
    /* Best effort: this is the log, so a failed write has nowhere to go. */
    (void)!write(fd, line, n > (int)sizeof line - 1 ? (int)sizeof line - 1 : n);
    close(fd);
}

/* The first of `cands` that exists and is executable, or NULL.
 *
 * FireOS 5 and FireOS 6 put the same tools in different places: WiFi bring-up
 * moved to /system/vendor, 6620_launcher became wmt_launcher, and a FireOS 6
 * /system ships no busybox at all, only toybox. Resolving by what is present
 * keeps one init for both kernels rather than two that drift — the same
 * "resolve by name, not by number" rule the rest of the project follows.
 */
static const char *first_exec(const char *const cands[])
{
    for (int i = 0; cands[i]; i++)
        if (access(cands[i], X_OK) == 0)
            return cands[i];
    return NULL;
}

/* busybox. OURS FIRST, on every layout. NULL when the image carries none, and
 * every caller then falls back as it always did, so an old image behaves
 * exactly as before rather than losing the network outright. Only meaningful
 * once /system and /data are mounted.
 *
 * The ordering is the point. Every other candidate here belongs to somebody
 * else: /system's copy is Amazon's on FireOS 5 and does not exist on FireOS 6,
 * and /data/local/bin is where a third-party root leaves one -- amonet v2's
 * OPTIONAL component, or a root zip from the XDA thread. Searching those first
 * means DHCP, ntpd and the system log are served by a binary of unknown
 * vintage that the user can remove by reflashing, and nothing reports the
 * swap. That is precisely how #524 happened: FireOS 6 appeared to work because
 * amonet had left a busybox behind, and the first clean install had no udhcpc
 * at all.
 *
 * So the answer is not "prefer ours where theirs is missing" but "use ours,
 * full stop". It is the one we build, pin, and test: 1.38.0, static, and
 * verified on hardware to bring up DHCP, the log and ~300 applets.
 *
 * This DOES change FireOS 5, which has run on Amazon's copy until now, and
 * that is deliberate rather than incidental. It is not a change under a
 * running device: a device only gets ours by being flashed with an image that
 * carries it, which is the same act that delivers the rest of the release.
 */
static const char *busybox_path(void)
{
    static const char *const c[] = { "/sbin/busybox", "/system/bin/busybox",
                                     "/system/xbin/busybox",
                                     "/data/local/bin/busybox", NULL };
    return first_exec(c);
}

/* The device's name, as an environment entry, because mksh will not read the
 * kernel hostname for itself — see the hostname block in main().
 *
 * TWO VALUES, and the difference is who is reading the prompt (Wil, 2026-09-21):
 *
 *   - Services get the SHORT one, and the dashboard's console is a service's
 *     child — the EchoMuse server's. Whoever opened it clicked a device tile
 *     to get there, so they already know which Echo this is; what the prompt
 *     can usefully add is which userspace they are talking to, against a
 *     FireOS device's `root@biscuit`.
 *   - The USB serial console gets the SERIAL one. Somebody at a cable may
 *     have three identical Echoes on the desk and no idea which one they
 *     plugged into, which is the case the kernel hostname was set for in the
 *     first place.
 *
 * Only the second matches `hostname`; that is the cost of the split and it is
 * worth naming here, because a prompt disagreeing with `hostname` is exactly
 * the kind of thing someone later "fixes" into one value.
 *
 * host_env_serial is initialised to the short form too, so anything spawned
 * before the hostname block still answers truthfully rather than "android". */
static const char host_env_short[] = "HOSTNAME=emos";
static char host_env_serial[96]    = "HOSTNAME=emos";

/* fork+exec, returning the pid. NULL-terminated argv, argv[0] is the path. */
static pid_t spawn(char *const argv[])
{
    pid_t pid = fork();
    if (pid == 0) {
        /* ANDROID_DATA: see start_console(). Services inherit this too, so
         * without it the tzdata warning lands in the log rather than on a
         * terminal, two lines per exec. */
        char *envp[] = { "HOME=/", "ANDROID_ROOT=/system", "ANDROID_DATA=/data",
                         "PATH=/sbin:/system/bin:/system/xbin",
                         (char *)host_env_short, NULL };
        int n = netlog_open();
        if (n < 0)
            n = open("/dev/null", O_RDWR);
        if (n >= 0) { dup2(n, 1); dup2(n, 2); if (n > 2) close(n); }
        int z = open("/dev/null", O_RDONLY);
        if (z >= 0) { dup2(z, 0); if (z > 0) close(z); }
        execve(argv[0], argv, envp);
        _exit(127);
    }
    return pid;
}

/* Read a small integer out of a sysfs file; -1 if it cannot be read. */
static int readint(const char *path)
{
    char b[32] = {0};
    int fd = open(path, O_RDONLY);
    if (fd < 0)
        return -1;
    int n = read(fd, b, sizeof b - 1);
    close(fd);
    return n > 0 ? atoi(b) : -1;
}

static int has_ip(const char *name)
{
    struct ifreq ifr;
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    if (s < 0)
        return 0;
    memset(&ifr, 0, sizeof ifr);
    strncpy(ifr.ifr_name, name, IFNAMSIZ - 1);
    int r = ioctl(s, SIOCGIFADDR, &ifr);
    close(s);
    return r == 0;
}

/* Run one command to completion and return its exit status. */
static int run_wait(char *const argv[])
{
    int st = 0;
    pid_t p = spawn(argv);
    if (p < 0)
        return -1;
    waitpid(p, &st, 0);
    return st;
}

/* Run one command with a bounded timeout (ms). Returns 0 on normal exit 0,
 * positive waitpid status on non-zero/signal exit, -1 on spawn error, or
 * -2 on timeout (after SIGKILL + reap). */
static int run_wait_timeout(char *const argv[], int timeout_ms)
{
    pid_t p = spawn(argv);
    if (p < 0)
        return -1;
    int st = 0;
    for (int elapsed = 0; elapsed < timeout_ms; elapsed += 50) {
        pid_t r = waitpid(p, &st, WNOHANG);
        if (r == p)
            return st;
        if (r < 0)
            return -1;
        usleep(50000);
    }
    kill(p, SIGKILL);
    waitpid(p, &st, 0);
    return -2;
}

/* Defined below, with the Amazon rolling-BCB helpers. */
static int bcb_mark_running_slot_successful(void);

/* /etc/resolv.conf from the DHCP lease (#1066).
 *
 * The device has NO working DNS otherwise: FireOS keeps resolvers in Android
 * properties rather than a file, there is no /system/etc/resolv.conf at all,
 * and dhcpcd's "could not set property" lines are it failing to publish them
 * to a property service we do not run.
 *
 * The servers come from the lease, DHCP option 6 (RFC 2132 3.8), from
 * whichever client this layout runs: Amazon's dhcpcd keeps the raw DHCPACK in
 * DHCPCD_LEASE, and the udhcpc hook writes $dns to UDHCPC_DNS. The gateway is
 * used only when the lease names no server, as before #1066, where it was
 * always used and a network whose router serves no DNS resolved nothing.
 * init is the one writer; update_resolv() runs every turn of net_main's loop,
 * so a renewal or a WiFi change reaches the file within one turn.
 */
#ifndef RESOLV_CONF
#define RESOLV_CONF  "/etc/resolv.conf"
#endif
#ifndef DHCPCD_LEASE
#define DHCPCD_LEASE "/data/misc/dhcp/dhcpcd-wlan0.lease"
#endif
#ifndef UDHCPC_DNS
#define UDHCPC_DNS   "/run/udhcpc-dns"
#endif
/* Made by the hook on bound/renew, removed before each udhcpc start: whether
 * THIS client got a lease. has_ip() cannot say -- the address of the network
 * before a WiFi change stays on wlan0 until a new lease replaces it. */
#ifndef UDHCPC_BOUND
#define UDHCPC_BOUND "/run/udhcpc-bound"
#endif
#ifndef DHCPCD_LEASE_DIR
#define DHCPCD_LEASE_DIR "/data/misc/dhcp"
#endif
#define AID_DHCP 1014

/* The directory dhcpcd keeps DHCPCD_LEASE in, as Android's init.rc makes it
 * (`mkdir /data/misc/dhcp 0770 dhcp dhcp`). Nothing else makes it under emOS,
 * and the wizard wipes /data, so on a fresh install dhcpcd (which drops to the
 * dhcp user) had nowhere to write a lease and the DNS fell back to the gateway
 * silently -- seen on C95. Writes only what differs: a chown to the same owner
 * still dirties the inode, and this runs every boot (eMMC wear). */
static int lease_dir_ready(const char *dir, uid_t uid, gid_t gid)
{
    struct stat sb;
    if (stat(dir, &sb) != 0) {
        if (mkdir(dir, 0770) != 0 || stat(dir, &sb) != 0)
            return -1;
    }
    if (!S_ISDIR(sb.st_mode))
        return -1;
    if ((sb.st_uid != uid || sb.st_gid != gid) && chown(dir, uid, gid) != 0)
        return -1;
    if ((sb.st_mode & 07777) != 0770 && chmod(dir, 0770) != 0)
        return -1;
    return 0;
}
/* MAXNS in bionic, musl and glibc: a fourth nameserver line is ignored. */
#define RESOLV_MAXNS 3

static char gwip[32];

/* Append an address to ns[] unless it is unusable or already there. */
static int add_ns(uint32_t *ns, int n, int max, const unsigned char *a)
{
    uint32_t v = (uint32_t)a[0] << 24 | a[1] << 16 | a[2] << 8 | a[3];
    if (v == 0 || v == 0xffffffffu || n >= max)
        return n;
    for (int i = 0; i < n; i++)
        if (ns[i] == v)
            return n;
    ns[n] = v;
    return n + 1;
}

/* Collect option `code` from one area of a DHCP message, concatenating
 * repeated instances (RFC 3396). Returns the new length of buf, or -1 for an
 * option that runs past the end of the area. *overload picks up option 52. */
static int dhcp_area(const unsigned char *a, size_t len, int code,
                     unsigned char *buf, int have, int cap, int *overload)
{
    size_t i = 0;
    while (i < len) {
        int t = a[i];
        if (t == 0) { i++; continue; }          /* pad */
        if (t == 255) break;                    /* end */
        if (i + 1 >= len || i + 2 + a[i + 1] > len)
            return -1;
        int l = a[i + 1];
        if (t == code) {
            if (have + l > cap)
                return -1;
            memcpy(buf + have, a + i + 2, l);
            have += l;
        } else if (t == 52 && overload && l == 1) {
            *overload = a[i + 2];
        }
        i += 2 + l;
    }
    return have;
}

/* The DNS servers in a raw DHCP reply (RFC 2131 message, RFC 2132 option 6),
 * at most max, in the order given. Options are read from the options field,
 * then file and sname when option 52 overloads them (RFC 3396 7's order).
 * Anything malformed reads as no servers, so the caller falls back. */
static int lease_dns(const unsigned char *b, size_t n, uint32_t *ns, int max)
{
    static const unsigned char magic[4] = { 99, 130, 83, 99 };
    if (n < 240 || b[0] != 2 || memcmp(b + 236, magic, 4) != 0)
        return 0;
    unsigned char buf[255 * 3];
    int overload = 0;
    int have = dhcp_area(b + 240, n - 240, 6, buf, 0, sizeof buf, &overload);
    if (have >= 0 && (overload & 1))
        have = dhcp_area(b + 108, 128, 6, buf, have, sizeof buf, NULL);
    if (have >= 0 && (overload & 2))
        have = dhcp_area(b + 44, 64, 6, buf, have, sizeof buf, NULL);
    if (have <= 0 || have % 4)
        return 0;
    int c = 0;
    for (int i = 0; i < have; i += 4)
        c = add_ns(ns, c, max, buf + i);
    return c;
}

/* The servers in udhcpc's $dns: dotted quads separated by spaces. A token
 * that is not exactly a.b.c.d is skipped. */
static int text_dns(const char *s, uint32_t *ns, int max)
{
    int c = 0;
    while (*s) {
        while (*s == ' ' || *s == '\t' || *s == '\n')
            s++;
        if (!*s)
            break;
        unsigned char a[4];
        int ok = 1, k = 0;
        for (; k < 4 && ok; k++) {
            int v = 0, d = 0;
            while (*s >= '0' && *s <= '9' && d < 4) { v = v * 10 + (*s++ - '0'); d++; }
            if (d == 0 || d > 3 || v > 255) ok = 0;
            a[k] = (unsigned char)v;
            if (k < 3) { if (*s == '.') s++; else ok = 0; }
        }
        if (ok && (*s == 0 || *s == ' ' || *s == '\t' || *s == '\n'))
            c = add_ns(ns, c, max, a);
        while (*s && *s != ' ' && *s != '\t' && *s != '\n')
            s++;
    }
    return c;
}

/* resolv.conf's text: the lease's servers, else the gateway, else nothing. */
static int resolv_text(const uint32_t *ns, int n, const char *gw, char *out, size_t sz)
{
    size_t o = 0;
    out[0] = 0;
    for (int i = 0; i < n && o < sz; i++)
        o += snprintf(out + o, sz - o, "nameserver %u.%u.%u.%u\n",
                      ns[i] >> 24, (ns[i] >> 16) & 0xff, (ns[i] >> 8) & 0xff, ns[i] & 0xff);
    if (n == 0 && gw[0])
        o += snprintf(out + o, sz - o, "nameserver %s\n", gw);
    return o < sz ? (int)o : -1;
}

static void read_gateway(char *out, size_t sz)
{
    FILE *f = fopen("/proc/net/route", "r");
    out[0] = 0;
    if (!f)
        return;
    char line[256], iface[32];
    unsigned dest, gw;
    while (fgets(line, sizeof line, f)) {
        if (sscanf(line, "%31s %x %x", iface, &dest, &gw) == 3 && dest == 0 && gw) {
            snprintf(out, sz, "%u.%u.%u.%u",
                     gw & 0xff, (gw >> 8) & 0xff, (gw >> 16) & 0xff, (gw >> 24) & 0xff);
            break;
        }
    }
    fclose(f);
}

/* dhcpcd's lease survives reboots in /data, so the one there at boot may be
 * another network's. It is believed only once dhcpcd has rewritten it. */
static struct stat lease_at_boot;
static int lease_at_boot_ok;

static void lease_snapshot(void)
{
    lease_at_boot_ok = stat(DHCPCD_LEASE, &lease_at_boot) == 0;
}

static int lease_fresh(const struct stat *st)
{
    return !lease_at_boot_ok || st->st_ino != lease_at_boot.st_ino
        || st->st_size != lease_at_boot.st_size
        || st->st_mtime != lease_at_boot.st_mtime;
}

/* The servers this boot's lease names, from either client. */
static int current_dns(uint32_t *ns, int max)
{
    char txt[512];
    int fd = open(UDHCPC_DNS, O_RDONLY);
    if (fd >= 0) {
        ssize_t r = read(fd, txt, sizeof txt - 1);
        close(fd);
        txt[r > 0 ? r : 0] = 0;
        return text_dns(txt, ns, max);
    }
    struct stat st;
    if (stat(DHCPCD_LEASE, &st) != 0 || !lease_fresh(&st))
        return 0;
    unsigned char b[4096];
    fd = open(DHCPCD_LEASE, O_RDONLY);
    if (fd < 0)
        return 0;
    ssize_t r = read(fd, b, sizeof b);
    close(fd);
    return r > 0 ? lease_dns(b, (size_t)r, ns, max) : 0;
}

/* Rewrite resolv.conf when what it should say has changed. /etc is the
 * ramdisk, but an unchanged file is still left alone. */
static void update_resolv(void)
{
    static char last[256];
    uint32_t ns[RESOLV_MAXNS];
    int n = current_dns(ns, RESOLV_MAXNS);
    /* gwip is also ntpd's server, so a turn with no route keeps the last. */
    char gw[32];
    read_gateway(gw, sizeof gw);
    if (gw[0])
        memcpy(gwip, gw, sizeof gwip);
    char want[256];
    if (resolv_text(ns, n, gw, want, sizeof want) <= 0 || strcmp(want, last) == 0)
        return;
    int fd = open(RESOLV_CONF ".tmp", O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (fd < 0)
        return;
    ssize_t w = write(fd, want, strlen(want));
    close(fd);
    if (w != (ssize_t)strlen(want) || rename(RESOLV_CONF ".tmp", RESOLV_CONF) != 0)
        return;
    memcpy(last, want, sizeof last);
    netlog("resolv.conf from %s: %s", n ? "the lease" : "the gateway", want);
}

/* Outbound-only packet filter, applied BEFORE the interface comes up.
 *
 * The device already holds no listening sockets at all — verified with
 * netstat, zero TCP and zero UDP — so there is nothing to connect to. This is
 * the second layer: it means a daemon that starts listening by accident, or a
 * future one added without thinking, is not reachable anyway. Stock FireOS
 * ships no rules whatsoever, so this is emOS being stricter than the thing it
 * replaces rather than catching up to it.
 *
 * A listener the user turns on opens its own port for as long as it runs:
 * the firmware's Sendspin player does (device/internal/firewall), so an Echo
 * with nothing enabled is still outbound-only.
 *
 * Order matters: every ACCEPT is installed before the policy flips to DROP, so
 * the window where everything is dropped never exists. And it runs before
 * ifup, so the interface is never up without the policy.
 *
 * Four exceptions, each needed and each verified on hardware:
 *
 *   - lo, or anything talking to itself breaks.
 *   - ESTABLISHED,RELATED — the replies to our own outbound connections. This
 *     is what makes "outbound only" work at all.
 *   - udp sport 67 -> dport 68: DHCP offers are broadcast, so they match no
 *     connection and conntrack cannot help. Without this the device gets no
 *     address.
 *   - udp sport 5353: mDNS responses. The device FINDS ITS CONTROLLER this
 *     way, so dropping these is a device that boots perfectly and never
 *     connects to anything. Tested by killing the server and watching it
 *     rediscover: "mDNS: found Clara server at 192.0.2.81:8767".
 *
 * ICMP is allowed deliberately. It is not attack surface in any meaningful
 * sense and ping is the cheapest way to tell whether a device is alive — the
 * diagnostic value outweighs the theoretical purity of dropping it. Remove
 * this line if that trade ever stops being worth it.
 *
 * IPv6 gets the same treatment; ICMPv6 must be allowed or IPv6 cannot
 * function at all (neighbour discovery rides it).
 *
 * Where the IPv6 policy cannot be set, IPv6 is switched OFF. FireOS 6's
 * system partition ships no ip6tables, so on every emOS device built beside
 * it the loop's ip6tables half failed and wlan0 took inbound IPv6 unfiltered
 * (15LE, 2026-09-30; FireOS 5's system has it and C95 was filtered). Nothing
 * here uses IPv6 — the controller link and mDNS both run over IPv4 — so an
 * unfilterable stack is removed rather than left open. `default` covers
 * wlan0, which the WiFi driver may not have created yet.
 */
static void firewall(void)
{
    char *fw[] = { "/system/bin/sh", "-c",
        "for T in iptables ip6tables; do "
        "  $T -F INPUT; "
        "  $T -A INPUT -i lo -j ACCEPT; "
        "  $T -A INPUT -m state --state ESTABLISHED,RELATED -j ACCEPT; "
        "  $T -A INPUT -p udp --sport 5353 -j ACCEPT; "
        "  $T -P INPUT DROP; "
        "  $T -P FORWARD DROP; "
        "done; "
        "iptables -I INPUT 4 -p udp --sport 67 --dport 68 -j ACCEPT; "
        "iptables -I INPUT 5 -p icmp -j ACCEPT; "
        "ip6tables -I INPUT 4 -p icmpv6 -j ACCEPT; "
        "if ! ip6tables -S INPUT 2>/dev/null | grep -q '^-P INPUT DROP'; then "
        "  for f in /proc/sys/net/ipv6/conf/*/disable_ipv6; do echo 1 > $f; done; "
        "  echo 'ipv6 disabled: no ip6tables policy'; "
        "fi", NULL };
    int st = run_wait(fw);
    netlog("firewall applied status=%d\n", st);
}

static int ifup(const char *name)
{
    struct ifreq ifr;
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    if (s < 0)
        return -1;
    memset(&ifr, 0, sizeof ifr);
    strncpy(ifr.ifr_name, name, IFNAMSIZ - 1);
    int r = ioctl(s, SIOCGIFFLAGS, &ifr);
    if (r == 0) {
        ifr.ifr_flags |= IFF_UP | IFF_RUNNING;
        r = ioctl(s, SIOCSIFFLAGS, &ifr);
    }
    close(s);
    return r;
}

/* Bring up WiFi, then supervise the two daemons that keep it up.
 *
 * This is Amazon's own sequence, read off a running FireOS device rather than
 * reconstructed: init.project.rc runs 6620_launcher, init.wifi.rc writes "1" to
 * /dev/wmtWifi, and wpa_supplicant/dhcpcd are started with the arguments the
 * running processes reported. Two steps had no counterpart in any rc file and
 * were found the hard way:
 *
 *   - wmt_loader must run FIRST. The stp/wmt/BT chrdevs are registered when it
 *     detects the chip over /dev/wmtdetect, so without it the majors simply do
 *     not exist and 6620_launcher sits idle forever with nothing to open.
 *
 *   - /etc must exist as a symlink to /system/etc. The kernel firmware loader
 *     searches /etc/firmware for WIFI_RAM_CODE, and our ramdisk has no /etc,
 *     so the combo chip powers on ("WMT turn on WIFI success!") and then
 *     wlanProbe fails on kalFirmwareOpen and no wlan0 is ever created. The
 *     symlink is the whole fix; it is not a WiFi thing at all, and anything
 *     else that goes looking under /etc or /vendor was equally broken.
 *
 * Writing "1" to /dev/wmtWifi blocks for ~13s while the chip is powered and the
 * firmware loaded, which is why this runs in its own process.
 */
/* The combo chip, brought up without Amazon's wmt_loader and wmt_launcher.
 *
 * On FireOS 6 those two do not work in emOS's environment: wmt_loader exits
 * 255, wmt_launcher runs but sits silent, WMT_OPID_HIF_CONF is never posted,
 * the chip never powers on, and the /dev/wmtWifi write returns EIO. They
 * coordinate through Android properties, and emOS has no property service --
 * but building one to satisfy them would make Amazon's userspace MORE
 * load-bearing, which is the wrong direction. So init talks to the kernel
 * driver itself.
 *
 * Everything here comes from MediaTek's GPL source (the conn_soc variant,
 * which is what this kernel is built from) and every number below was checked
 * against the running driver on hardware, 2026-09-12.
 *
 * Two steps, and the second is the whole reason Amazon ships a launcher:
 *
 *   1. SET_PATCH_NAME then SET_STP_MODE. The SET_STP_MODE handler calls
 *      wmt_lib_set_hif() and posts WMT_OPID_HIF_CONF -- the "WMT HIF info
 *      added" line. Its argument is (fm << 4) | stp. A value it does not
 *      recognise is rejected by wmt_lib_set_hif with no hardware touched, so
 *      getting it wrong fails safe.
 *
 *   2. A daemon loop. Powering the chip makes the driver ask USERSPACE to
 *      locate the firmware patches: it posts the string "srh_patch" and
 *      blocks. The answer is SET_PATCH_NUM, then one SET_PATCH_INFO per
 *      patch, then "ok" written back to release it. The driver does not care
 *      who answers -- there is no registration of any kind -- so init answers.
 *      Without this, power-on dies at "patch info perpare fail" and there is
 *      no wlan0.
 */
#define WMT_IOC_MAGIC             0xa0
#define WMT_IOCTL_SET_PATCH_NAME  _IOW(WMT_IOC_MAGIC, 4, char *)
#define WMT_IOCTL_SET_STP_MODE    _IOW(WMT_IOC_MAGIC, 5, int)
#define WMT_IOCTL_SET_PATCH_NUM   _IOW(WMT_IOC_MAGIC, 14, int)
#define WMT_IOCTL_SET_PATCH_INFO  _IOW(WMT_IOC_MAGIC, 15, char *)

/* wmt_dev.h: STP_UART_FULL 1, STP_UART_MAND 2, STP_BTIF_FULL 3, STP_SDIO 4.
 * wmt_core.h: WMT_FM_I2C 1, WMT_FM_COMM 2.
 * biscuit is BTIF -- the driver reports back "hifType 2" for this value. */
#define WMT_STP_BTIF_FULL 0x3
#define WMT_FM_COMM       0x2
#define WMT_HIF_ARG       ((WMT_FM_COMM << 4) | WMT_STP_BTIF_FULL)

/* Radar's kernel also wants what Amazon's radar launcher sends, captured from
 * it with an ioctl shim in #687 and confirmed there on two units: the chip id
 * on /dev/wmtdetect first, then three calls on stpwmt after SET_STP_MODE.
 * Without them SET_STP_MODE succeeds, the HIF stays unset and the wmtWifi
 * write fails EIO. Names from MediaTek's wmt_dev.c and wmt_detect.c. */
#define WMT_DETECT_IOC_MAGIC        'w'
#define WMT_DETECT_SET_CHIP_ID      _IOW(WMT_DETECT_IOC_MAGIC, 1, int)
#define WMT_IOCTL_LPBK_POWER_CTRL   _IOW(WMT_IOC_MAGIC, 7, int)
#define WMT_IOCTL_SET_LAUNCHER_KILL _IOW(WMT_IOC_MAGIC, 13, int)
#define WMT_IOCTL_COREDUMP_CTRL     _IOW(WMT_IOC_MAGIC, 24, int)
#define RADAR_CHIP_ID               0x8163

#define WMT_PATCH_MAX 8

/* WMT_PATCH_INFO, wmt_lib.h. The layout is fixed by the driver's
 * copy_from_user, so the field order and the 256-byte name are not ours to
 * choose. */
struct wmt_patch_info {
    uint32_t seq;
    uint8_t  addr[4];
    uint8_t  name[256];
};

/* The four address bytes the driver splices into WMT_PATCH_P_ADDRESS_CMD.
 *
 * Taken from Amazon's own wmt_launcher, observed live under an LD_PRELOAD
 * ioctl shim on a rooted FireOS 6 (2026-09-12) rather than guessed: it sends
 * 00 00 06 00 for ROMv2_lm_patch_1_0_hdr.bin and 00 00 0e f0 for
 * ROMv2_lm_patch_1_1_hdr.bin. The two live bytes are at header offset 0x1A
 * and the top two are ZERO -- 0x18 is the tail of ucPLat in the 28-byte
 * WMT_PATCH header (ucDateTime[16], u2HwVer, u2SwVer, u4PatchVer, ucPLat[4]),
 * and sending all four from 0x18 puts rubbish in the high half. */
#define WMT_PATCH_ADDR_OFF 0x1A

static int wmt_patch_addr(const char *path, uint8_t out[4])
{
    int fd = open(path, O_RDONLY);
    if (fd < 0)
        return -1;
    uint8_t hdr[WMT_PATCH_ADDR_OFF + 2];
    ssize_t n = read(fd, hdr, sizeof hdr);
    close(fd);
    if (n < (ssize_t)sizeof hdr)
        return -1;
    out[0] = 0;
    out[1] = 0;
    out[2] = hdr[WMT_PATCH_ADDR_OFF];
    out[3] = hdr[WMT_PATCH_ADDR_OFF + 1];
    return 0;
}

/* Answer one "srh_patch". Returns the number of patches reported. */
static int wmt_answer_patches(int fd, const char *dir)
{
    char names[WMT_PATCH_MAX][256];
    int n = 0;
    DIR *d = opendir(dir);
    struct dirent *de;

    if (!d)
        return 0;
    while (n < WMT_PATCH_MAX && (de = readdir(d))) {
        size_t l = strlen(de->d_name);
        /* The ROM patches are the *_hdr.bin files; WIFI_RAM_CODE_* and the
         * .cfg in the same directory are not patches and must not be
         * counted, or the driver waits for a download that never comes. */
        if (l > 8 && !strcmp(de->d_name + l - 8, "_hdr.bin"))
            snprintf(names[n++], sizeof names[0], "%s", de->d_name);
    }
    closedir(d);
    if (!n)
        return 0;

    /* Download order is the driver's `dowloadSeq`, 1-based. The files sort
     * into it by name (…_1_0_hdr, …_1_1_hdr), so sort rather than trust
     * readdir, whose order is the filesystem's and not stable. */
    for (int i = 0; i < n; i++)
        for (int j = i + 1; j < n; j++)
            if (strcmp(names[j], names[i]) < 0) {
                char t[256];
                memcpy(t, names[i], sizeof t);
                memcpy(names[i], names[j], sizeof t);
                memcpy(names[j], t, sizeof t);
            }

    if (ioctl(fd, WMT_IOCTL_SET_PATCH_NUM, n) < 0) {
        netlog("wmt: SET_PATCH_NUM(%d) failed errno=%d\n", n, errno);
        return 0;
    }
    for (int i = 0; i < n; i++) {
        struct wmt_patch_info pi;
        char full[512];

        memset(&pi, 0, sizeof pi);
        /* Download order runs BACKWARDS through the sorted names: Amazon's
         * launcher gives ROMv2_lm_patch_1_0 seq 2 and ..._1_1 seq 1, so the
         * higher-numbered file is downloaded first. Observed live; assigning
         * 1,2 in name order sends them in the wrong order. */
        pi.seq = n - i;
        /* Checked for the same reason as pi.name below: a truncated path is
         * opened exactly as given. GCC 13 flags it unchecked. */
        int fn = snprintf(full, sizeof full, "%s%s", dir, names[i]);
        if (fn < 0 || (size_t)fn >= sizeof full)
            netlog("wmt: patch path too long (%d bytes, max %d): %s%s\n",
                   fn, (int)sizeof full - 1, dir, names[i]);
        if (wmt_patch_addr(full, pi.addr))
            netlog("wmt: no header address in %s\n", names[i]);
        /* FULL PATH, not a bare name. wmt_dev_patch_get does not use
         * request_firmware -- it filp_open()s this string exactly as given,
         * from kernel context, so a bare name is opened relative to / and
         * fails with "load file (…) fail, iRet(-1)". SET_PATCH_NAME does not
         * get prepended for us. */
        /* Truncation is CHECKED, not assumed away. pi.name is 256 bytes and
         * `full` is built in 512, so a long enough firmware directory would
         * hand the kernel a path that is merely a prefix — and by the note
         * above, the kernel opens this string exactly as given. The failure
         * is then "load file (…) fail" from kernel context and a device whose
         * wlan0 never appears, which is a long way from a buffer size.
         *
         * Real paths run ~45 characters, so this cannot fire today. It is
         * here because the cost of being wrong is an evening, and the cost of
         * the check is a comparison. */
        int pn = snprintf((char *)pi.name, sizeof pi.name, "%s", full);
        if (pn < 0 || (size_t)pn >= sizeof pi.name)
            netlog("wmt: patch path too long (%d bytes, max %d): %s\n",
                   pn, (int)sizeof pi.name - 1, full);
        if (ioctl(fd, WMT_IOCTL_SET_PATCH_INFO, &pi) < 0)
            netlog("wmt: SET_PATCH_INFO(%d,%s) failed errno=%d\n",
                   pi.seq, names[i], errno);
    }
    return n;
}

/* Stand in for wmt_launcher for as long as the chip is up.
 *
 * Never returns. The driver blocks its power-on inside wmt_ctrl_ul_cmd until
 * this answers, so the loop has to outlive the bring-up rather than run once:
 * a chip reset asks again. */
static void wmt_daemon(int fd, const char *dir)
{
    for (;;) {
        struct pollfd pfd = { .fd = fd, .events = POLLIN };
        if (poll(&pfd, 1, -1) < 0) {
            if (errno == EINTR)
                continue;
            netlog("wmt: poll failed errno=%d\n", errno);
            return;
        }
        char cmd[64] = { 0 };
        ssize_t n = read(fd, cmd, sizeof cmd - 1);
        if (n <= 0) {
            /* Readable with nothing to read: radar's stpwmt does this while
             * the chip is between power cycles. Without the pause it spins. */
            usleep(50000);
            continue;
        }
        cmd[n] = '\0';
        if (!strncmp(cmd, "srh_patch", 9)) {
            int got = wmt_answer_patches(fd, dir);
            netlog("wmt: srh_patch -> %d patch(es)\n", got);
            /* Anything but "ok" is read as failure by the driver, so say ok
             * only when we actually found something. */
            if (write(fd, got ? "ok" : "fail", got ? 2 : 4) < 0)
                netlog("wmt: reply failed errno=%d\n", errno);
        } else {
            netlog("wmt: unhandled daemon cmd '%s'\n", cmd);
            if (write(fd, "fail", 4) < 0)
                netlog("wmt: reply failed errno=%d\n", errno);
        }
    }
}

/* Configure the HIF and fork the daemon. Returns 0 when the HIF took.
 *
 * On radar the daemon is forked FIRST, because the power-on its setup calls
 * start asks for patches before they return, and nobody would answer. */
static int wmt_bringup(const char *patch_dir, int radar)
{
    if (radar) {
        int det = open("/dev/wmtdetect", O_RDWR);
        int r = det < 0 ? -1 : ioctl(det, WMT_DETECT_SET_CHIP_ID, RADAR_CHIP_ID);
        netlog("wmt: radar chip id 0x%x rc=%d errno=%d\n", RADAR_CHIP_ID, r,
               r ? errno : 0);
        if (det >= 0)
            close(det);
    }
    int fd = open("/dev/stpwmt", O_RDWR);
    if (fd < 0) {
        netlog("wmt: open /dev/stpwmt failed errno=%d\n", errno);
        return -1;
    }
    if (ioctl(fd, WMT_IOCTL_SET_PATCH_NAME, patch_dir) < 0)
        netlog("wmt: SET_PATCH_NAME failed errno=%d\n", errno);

    pid_t p = -1;
    if (radar && (p = fork()) == 0) {
        wmt_daemon(fd, patch_dir);
        _exit(0);
    }

    int r = ioctl(fd, WMT_IOCTL_SET_STP_MODE, WMT_HIF_ARG);
    netlog("wmt: SET_STP_MODE(0x%x) rc=%d errno=%d\n",
           WMT_HIF_ARG, r, r ? errno : 0);
    if (r < 0) {
        if (p > 0)
            kill(p, SIGKILL);
        close(fd);
        return -1;
    }

    if (radar) {
        /* LPBK_POWER_CTRL takes a POINTER: given the value it runs the whole
         * power-on and then fails the copy-out with EFAULT (#687). */
        int zero = 0, one = 1;
        int c = ioctl(fd, WMT_IOCTL_COREDUMP_CTRL, zero);
        int k = ioctl(fd, WMT_IOCTL_SET_LAUNCHER_KILL, zero);
        int l = ioctl(fd, WMT_IOCTL_LPBK_POWER_CTRL, &one);
        netlog("wmt: radar setup coredump=%d launcher=%d power=%d errno=%d\n",
               c, k, l, errno);
    } else if ((p = fork()) == 0) {
        wmt_daemon(fd, patch_dir);
        _exit(0);
    }
    /* The parent keeps its own copy closed: the daemon owns the fd, and the
     * driver's command state is per-open. */
    close(fd);
    return p > 0 ? 0 : -1;
}

/* Where the WiFi credentials come from, and why it is NOT Android's file.
 *
 * /data survives a boot-partition write and is shared with whatever else the
 * device can boot. Boot FireOS 6 from the other slot and Amazon's supplicant
 * rewrites /data/misc/wifi/wpa_supplicant.conf with fields our build rejects
 * (p2p_no_group_iface, max_oper_chwidth) -- and ONE unparsable field discards
 * the WHOLE network block, so the device returns to emOS with no WiFi and no
 * way to report it except over a cable. Same lesson as console.pw: anything
 * on /data belongs to whoever wrote it last, not to us.
 *
 * emOS therefore keeps its own file in a namespace nothing else writes, and
 * falls back to Android's only when it has none of its own -- which is a
 * device that crossed over from a FireOS install and has not been told its
 * network yet. */
#define EMOS_WPA_CONF    "/data/emos/wpa.conf"
#define ANDROID_WPA_CONF "/data/misc/wifi/wpa_supplicant.conf"

static const char *wpa_conf(void)
{
    if (access(EMOS_WPA_CONF, R_OK) == 0)
        return EMOS_WPA_CONF;
    if (access(ANDROID_WPA_CONF, R_OK) == 0)
        return ANDROID_WPA_CONF;
    return NULL;
}

/* A WiFi change the firmware never confirmed (device/internal/wifi): its
 * marker, and the old conf it backed up beside the one it wrote (ours; the
 * second path is where firmware before 2026-11 put it).
 *
 * The firmware undoes an unconfirmed change itself, in RecoverIfPending at
 * start, but it starts only after /run/net-up. A new network that gives no
 * address therefore stranded the Echo for good: no address, so no firmware,
 * so no undo (#1163, 2026-11-19). So init puts the old conf back when a boot
 * has had no network for WIFI_UNDO_TURNS with a change still pending, and
 * leaves the marker and backup: the firmware, once up, restores the same
 * bytes again, clears both and reports the failed change to the controller. */
#define WIFI_PENDING     "/data/local/etc/echomuse/wifi_pending"
#define WIFI_BAK         EMOS_WPA_CONF ".echomuse-bak"
#define WIFI_BAK_OLD     ANDROID_WPA_CONF ".echomuse-bak"
#define WIFI_UNDO_TURNS  36             /* 5s turns: three minutes */

/* Copy the backup over `conf`, owner and mode taken from `cur` (the conf the
 * supplicant reads now, so it can still read this one), through a temp file
 * and a rename so a power cut leaves one whole conf or the other. Returns
 * 1 when restored, 0 when there is nothing to undo, -1 on failure. */
static int wifi_undo(const char *marker, const char *bak, const char *bak_old,
                     const char *conf, const char *cur)
{
    if (access(marker, F_OK) != 0)
        return 0;
    const char *from = access(bak, R_OK) == 0 ? bak
                     : access(bak_old, R_OK) == 0 ? bak_old : NULL;
    if (!from)
        return 0;
    int in = open(from, O_RDONLY);
    if (in < 0)
        return -1;
    struct stat st, cs;
    if (fstat(in, &st) != 0 || st.st_size <= 0) { close(in); return -1; }
    char tmp[256];
    snprintf(tmp, sizeof tmp, "%s.undo", conf);
    int out = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    if (out < 0) { close(in); return -1; }
    int rc = copy_range(in, out, st.st_size);
    if (rc == 0 && cur && stat(cur, &cs) == 0) {
        if (fchown(out, cs.st_uid, cs.st_gid) != 0 ||
            fchmod(out, cs.st_mode & 07777) != 0)
            rc = -1;
    }
    if (rc == 0 && fsync(out) != 0)
        rc = -1;
    close(out);
    close(in);
    if (rc != 0 || rename(tmp, conf) != 0) {
        unlink(tmp);
        return -1;
    }
    return 1;
}

/* The control socket directory is declared INSIDE the conf, so it cannot be a
 * constant: em-wifi declares /data/emos/sockets and a wizard-provisioned device
 * Android's, and wpa_conf() prefers ours the moment it exists.
 *
 * Getting it wrong is silent -- the only caller is the reassociate nudge below,
 * and without that the supplicant sat at DISCONNECTED for three minutes instead
 * of associating in ten seconds. Default is Android's, what every earlier conf
 * declared. */
#define WPA_CTRL_DEFAULT "/data/misc/wifi/sockets"

static void wpa_ctrl_dir(const char *conf, char *out, size_t n)
{
    snprintf(out, n, "%s", WPA_CTRL_DEFAULT);
    int fd = open(conf, O_RDONLY);
    if (fd < 0)
        return;
    char b[4096];
    int r = (int)read(fd, b, sizeof b - 1);
    close(fd);
    if (r <= 0)
        return;
    b[r] = 0;
    /* Last declaration wins, as in hostap: wpa_config_process_global is called
     * per line and overwrites. */
    for (char *p = b; p; ) {
        char *line = p;
        char *nl = strchr(p, '\n');
        p = nl ? nl + 1 : NULL;
        if (nl)
            *nl = 0;
        while (*line == ' ' || *line == '\t')
            line++;
        if (strncmp(line, "ctrl_interface=", 15) != 0)
            continue;
        char *v = line + 15;
        /* Amazon's uses "DIR=/path GROUP=wifi"; ours a bare path. */
        if (strncmp(v, "DIR=", 4) == 0)
            v += 4;
        char *sp = strpbrk(v, " \t");
        if (sp)
            *sp = 0;
        /* Relative means an abstract namespace, which wpa_cli -p cannot
         * address. */
        if (*v == '/')
            snprintf(out, n, "%s", v);
    }
}

/* The Dot 3's WiFi is an MT7668 on SDIO: two kernel modules and no WMT
 * stack, so no wmt_loader, no launcher and no /dev/wmtWifi. Under FireOS
 * its init loads them; under emOS nothing does.
 *
 * The firmware path is set FIRST. Without it the driver's direct load fails
 * -2 and the kernel falls back to the user helper, which waits out its
 * timeout once per file with nobody to answer (41C8, 2026-10-24). Never
 * unload mid-probe: an rmmod then panicked the kernel. */
#define SDIO_FW_DIR "/system/vendor/firmware"

static int sdio_wifi_bringup(void)
{
    static const char *const mods[] = {
        "/system/lib/modules/wlan_mt76x8_sdio_prealloc.ko",
        "/system/lib/modules/wlan_mt76x8_sdio.ko", NULL };
    int r = wr("/sys/module/firmware_class/parameters/path", SDIO_FW_DIR);
    netlog("wifi: firmware path rc=%d errno=%d\n", r, r ? errno : 0);
    for (int i = 0; mods[i]; i++) {
        int fd = open(mods[i], O_RDONLY | O_CLOEXEC);
        if (fd < 0) {
            netlog("wifi: open %s failed errno=%d\n", mods[i], errno);
            return -1;
        }
        long m = syscall(SYS_finit_module, fd, "", 0);
        int e = errno;
        close(fd);
        netlog("wifi: load %s rc=%ld errno=%d\n", mods[i], m, m ? e : 0);
        /* EEXIST: already loaded, by an earlier stage or by hand. */
        if (m && e != EEXIST)
            return -1;
    }
    return 0;
}

/* The udhcpc hook. $dns goes to a file for update_resolv(), written whole
 * and renamed so init never reads half of it; written even when empty, so a
 * new network without DNS falls back to its own gateway rather than keeping
 * the last one's servers. The old default route is removed first: a second
 * `route add default` fails, and kept the previous network's. $router may
 * list several; the first is used. Returns snprintf's length. */
static int udhcpc_hook(char *out, size_t sz, const char *bbp)
{
    return snprintf(out, sz,
             "#!/system/bin/sh\n"
             "[ \"$1\" = bound ] || [ \"$1\" = renew ] || exit 0\n"
             ": > " UDHCPC_BOUND "\n"
             "%s ifconfig $interface $ip netmask $subnet\n"
             "if [ -n \"$router\" ]; then %s route del default 2>/dev/null;"
             " %s route add default gw ${router%%%% *}; fi\n"
             "echo \"$dns\" > " UDHCPC_DNS ".tmp && %s mv " UDHCPC_DNS ".tmp " UDHCPC_DNS "\n",
             bbp, bbp, bbp, bbp);
}

/* The donut's Bluetooth is the same MT7668 behind its own module, which
 * FireOS loads and nothing here did, so /dev/stpbt never existed under emOS.
 * Loaded after WiFi (measured on 41C8, 2026-11-07: the ROM patch downloads
 * from SDIO_FW_DIR in ~280ms with wlan0 up, and the link stayed up), and the
 * node made from the uevent it registers (BT_chrdev, DEVNAME=stpbt). A
 * failure costs Bluetooth only: WiFi is already up and the firmware's
 * scanner reports the missing node. */
static void sdio_bt_bringup(void)
{
    static const char mod[] = "/system/lib/modules/btmtksdio.ko";
    int fd = open(mod, O_RDONLY | O_CLOEXEC);
    if (fd < 0) {
        netlog("bt: open %s failed errno=%d\n", mod, errno);
        return;
    }
    long m = syscall(SYS_finit_module, fd, "", 0);
    int e = errno;
    close(fd);
    netlog("bt: load %s rc=%ld errno=%d\n", mod, m, m ? e : 0);
    if (m && e != EEXIST)
        return;
    netlog("bt: nodes after load=%d\n", mknodes());
}

#define UDHCPC_SCRIPT "/tmp/udhcpc.sh"

/* Whether the next udhcpc asks for its replies broadcast (-B).
 *
 * Neither answer works on every network, and both failures are total: the
 * client sees no OFFER, sends no REQUEST, and the Echo sits associated with
 * no address for as long as it runs.
 *
 *   - #704/#714: a FireOS 6 Dot 2 got no lease until -B was added, so the
 *     router's unicast replies never reached it.
 *   - #1163 (two reporters, 2026-11 and 2026-12): with -B, the router logs
 *     DHCPDISCOVER and DHCPOFFER to 255.255.255.255, and the Echo never sends
 *     a REQUEST. Some access points (guest networks, broadcast filtering)
 *     never deliver a broadcast reply. A WiFi change from the dashboard to such
 *     a network is reverted ("no IP"), so it looks like it did not stick.
 *
 * Reproduced off-device with busybox udhcpc and dnsmasq across a veth, dropping
 * one kind of reply: -B with broadcasts dropped and no -B with unicast to the
 * client's MAC dropped never bind; every other pairing binds at once.
 *
 * So the client takes turns: each start that ended without a lease flips the
 * mode, and a start after a lease begins from the mode that got it. RFC 2131
 * 4.1 leaves the flag to the client, and a client that cannot know which its
 * path delivers can only try both. `fails` is consecutive starts without a
 * lease; `last` the mode that last bound, or -1 before any. -B first, as
 * every device bound before this change. */
static int dhcp_broadcast(int fails, int last)
{
    int first = last < 0 ? 1 : !!last;
    return (fails & 1) ? !first : first;
}

/* 24 turns of a 5s loop = two minutes. */
#define WIFI_FAIL_TURNS 24

static void net_main(void)
{
    /* FireOS 6 moved the combo-chip tools under /system/vendor and renamed
     * the launcher; its own init.connectivity.rc runs
     * `wmt_launcher -p /vendor/firmware/`, which is where its kernel's
     * compiled-in firmware path points too. Same sequence, other paths. */
    static const char *const loaders[] = { "/system/bin/wmt_loader",
                                           "/system/vendor/bin/wmt_loader", NULL };
    const char *ldr = first_exec(loaders);
    /* The donut has neither launcher but is a FireOS 6 userspace, so it takes
     * the vendor layout's supplicant and DHCP. */
    int sdio = is_dot3_board();
    int vendor = sdio || (access("/system/bin/6620_launcher", X_OK) != 0
                          && access("/system/vendor/bin/wmt_launcher", X_OK) == 0);
    char *loader[] = { (char *)(ldr ? ldr : loaders[0]), NULL };
    char *launch[] = { vendor ? "/system/vendor/bin/wmt_launcher"
                              : "/system/bin/6620_launcher", "-p",
                       vendor ? "/system/vendor/firmware/"
                              : "/system/etc/firmware/", NULL };
    /* Prefer emOS's own supplicant when the image carries one.
     *
     * FireOS 6's /system/bin/wpa_supplicant cannot be used here at all: it is
     * linked against Android IPC and aborts before main() when /dev/binder is
     * absent, which it is under emOS. Ours is hostap 2.10 built static for
     * ARM32 with nl80211 and internal crypto (emos/tools/build-wpa-
     * supplicant.sh), so it needs nothing from Android.
     *
     * The fallback is deliberate rather than tidy: a FireOS 5 image built
     * without the binary keeps using Amazon's, which works on the fleet today
     * and should not be swapped for something untested by a build-time
     * default. Drop the binary in and it is preferred; leave it out and
     * nothing changes. */
    const char *bbp = busybox_path();
    if (!bbp)
        bbp = "/system/bin/busybox";
    static const char *const supps[] = { "/sbin/wpa_supplicant",
                                         "/system/bin/wpa_supplicant", NULL };
    const char *sup = first_exec(supps);
    netlog("wifi tools: %s layout, loader %s, supplicant %s\n",
           sdio ? "SDIO modules" : vendor ? "vendor (FireOS 6)"
                                         : "system (FireOS 5)",
           sdio ? "none" : loader[0],
           sup ? sup : supps[1]);
    char cflag[160] = "-c" ANDROID_WPA_CONF;
    char *supp[]   = { (char *)(sup ? sup : supps[1]), "-iwlan0", "-Dnl80211",
                       cflag, "-e/data/misc/wifi/entropy.bin", NULL };
    /* DHCP: Amazon's dhcpcd on FireOS 5, busybox udhcpc on FireOS 6.
     *
     * FireOS 6's /system/bin/dhcpcd aborts under emOS for the same reason its
     * wpa_supplicant does -- Android IPC it cannot reach -- so on that layout
     * it is not an option at all. busybox udhcpc needs a script to do anything
     * with a lease it gets, which is written below; without one it obtains an
     * address and discards it, which reads as a DHCP failure and is not.
     *
     * FireOS 5 keeps dhcpcd: it works on the fleet today. */
    /* Sized generously: the busybox path is itself up to ~40 bytes and appears
     * four times, and snprintf truncates SILENTLY -- a short buffer here cost a
     * boot with an address but no default route, because the line that adds
     * it was cut in half. */
    char udhcpc_script[1024];
    int sl = udhcpc_hook(udhcpc_script, sizeof udhcpc_script, bbp);
    if (sl >= (int)sizeof udhcpc_script)
        netlog("udhcpc script truncated (%d bytes)\n", sl);
    /* Not wr(): that is for sysfs and opens O_WRONLY without O_CREAT, so it
     * cannot make a file that does not exist yet. */
    int sfd = open(UDHCPC_SCRIPT, O_WRONLY | O_CREAT | O_TRUNC, 0755);
    if (sfd >= 0) {
        ssize_t sw = write(sfd, udhcpc_script, strlen(udhcpc_script));
        close(sfd);
        if (sw < 0)
            netlog("udhcpc script write failed errno=%d\n", errno);
    } else {
        netlog("udhcpc script create failed errno=%d\n", errno);
    }

    char *dhcp_fos5[] = { "/system/bin/dhcpcd", "-ABK", "-f",
                          "/system/etc/dhcpcd/dhcpcd.conf", "wlan0", NULL };
    /* -n -t 3 -T 2: give up after three DISCOVERs two seconds apart and
     * exit, so the loop below restarts it the other way (dhcp_broadcast)
     * within a turn. The firmware reverts a WiFi change that has no address
     * 20s after association (ipTimeout in device/internal/wifi), so both modes
     * must get a try inside that: ~6s + up to one 5s turn + ~6s. -n changes
     * nothing once bound; a lost lease later exits the same way. The
     * unicast argv is the same list with -B left out. */
    char *dhcp_fos6[] = { "/sbin/udhcpc", "-B", "-f", "-n", "-t", "3", "-T", "2",
                          "-i", "wlan0", "-s", (char *)UDHCPC_SCRIPT, NULL };
    char *dhcp_fos6_ucast[] = { "/sbin/udhcpc", "-f", "-n", "-t", "3", "-T", "2",
                                "-i", "wlan0", "-s", (char *)UDHCPC_SCRIPT, NULL };
    int dhcp_fails = 0, dhcp_last = -1, dhcp_bcast = 1;
    if (!vendor && lease_dir_ready(DHCPCD_LEASE_DIR, AID_DHCP, AID_DHCP) != 0)
        netlog("%s not usable (errno=%d): DNS will come from the gateway\n",
               DHCPCD_LEASE_DIR, errno);
    lease_snapshot();
    int st = 0, r;

    pid_t launcher = -1;
    if (sdio) {
        if (sdio_wifi_bringup())
            netlog("wifi: module load failed, wlan0 will not appear\n");
        else
            sdio_bt_bringup();
    } else {
        waitpid(spawn(loader), &st, 0);
        netlog("wmt_loader status=%d\n", st);
        /* wmt_loader's chip detection is what registers stpwmt and stpbt. */
        netlog("wmt: nodes after loader=%d\n", mknodes());

        /* FireOS 6's wmt_launcher does not work here (see wmt_bringup
         * above), so on that layout emOS configures the HIF and answers patch
         * searches itself. FireOS 5's 6620_launcher is left alone: it works
         * today on the fleet, and replacing a working path with an untested
         * one is not a trade worth making until ours has run on hardware. */
        if (vendor) {
            if (wmt_bringup("/system/vendor/firmware/", board() == BOARD_RADAR))
                netlog("wmt: bring-up failed, wlan0 will not appear\n");
        } else {
            launcher = spawn(launch);
        }
        sleep(2);

        mknodes();                          /* wmtWifi, once the chip is up */
        r = wr("/dev/wmtWifi", "1");
        netlog("wmtWifi=1 rc=%d errno=%d\n", r, r ? errno : 0);
    }

    for (int i = 0; i < 20 && access("/sys/class/net/wlan0", F_OK); i++)
        sleep(1);
    firewall();                 /* before the interface is ever up */
    /* ssh waits for this: firewall() flushes INPUT, which would drop the
     * port 22 rule if ssh_main had opened it first. A new inode each time,
     * so a respawned net's flush tells ssh_main to admit port 22 again. */
    unlink(FW_MARK);
    close(open(FW_MARK, O_WRONLY | O_CREAT, 0644));
    r = ifup("wlan0");
    netlog("wlan0 present=%d ifup=%d\n",
         access("/sys/class/net/wlan0", F_OK) == 0, r);
    bootstep = 9; led_step();                    /* 10: wlan0 exists */

    /* Supervise, driven by wlan0's carrier rather than by a fixed sequence.
     *
     * Two things were measured on hardware and neither is defensive coding:
     *
     *   - wpa_supplicant does NOT associate on its own here. Started fresh at
     *     boot it sat at wpa_state=DISCONNECTED for three minutes with its
     *     network enabled and unblocked; a single `wpa_cli reassociate`
     *     connected it in under ten seconds. So it gets nudged until carrier.
     *
     *   - dhcpcd must not start before association. Stock gets away with
     *     starting it early because Android's framework restarts it on link
     *     events; ours is given -K (ignore link messages) to match stock, so a
     *     dhcpcd started pre-association exhausts its attempts, keeps running,
     *     and never retries — a device associated to the AP with no address.
     *
     * dhcpcd is therefore started only once carrier is up, killed when carrier
     * goes away, and killed (to be respawned) if it has held carrier for 20s
     * without getting an address.
     */
    /* Ours when the image carries it, Amazon's otherwise, as for the
     * supplicant. -p is filled in from the conf at each (re)start. */
    static const char *const clis[] = { "/sbin/wpa_cli",
                                        "/system/bin/wpa_cli", NULL };
    const char *cli = first_exec(clis);
    char pflag[160] = "-p" WPA_CTRL_DEFAULT;
    char *reassoc[] = { (char *)(cli ? cli : clis[1]), pflag,
                        "-iwlan0", "reassociate", NULL };
    /* ntpd is pointed at the GATEWAY by IP, never at a hostname.
     *
     * bionic resolves DNS through Android's property service, not
     * /etc/resolv.conf, so a bionic-linked binary has no working resolver on a
     * device with no property service — busybox ntpd fails "bad address
     * pool.ntp.org" however correct that file is. (Our Go firmware is fine: Go
     * carries its own resolver and does read the file.)
     *
     * The gateway is the best available guess at a reachable time source and
     * many home routers serve NTP; where it does not, the clock stays wrong
     * and says so in this log rather than silently half-working.
     *
     * Client only. busybox ntpd SERVES time if given -l, and emOS holds no
     * inbound sockets at all — every daemon added here has to keep it that way.
     */
    const char *bb_ntp = busybox_path();
    char *ntpd[] = { (char *)(bb_ntp ? bb_ntp : "/system/bin/busybox"),
                     "ntpd", "-n", "-p", gwip, NULL };
    pid_t wpa = -1;
    pid_t dhc = -1, ntp = -1;
    int nudges = 0, dry = 0, netup = 0, confirmed = 0, nosusp_done = 0;
    int bcb_tries = 0, was_trial = 0;
    /* Loop turns spent with a conf in place but no carrier. The ring goes red
     * after WIFI_FAIL_TURNS of them, because at that point the credentials
     * exist and are not working, which is a fault worth showing. Waiting with
     * NO conf is not a fault and never turns it red -- see below. */
    int nocarrier = 0, said_fail = 0, said_noconf = 0;
    int offline = 0, undone = 0;                /* see wifi_undo */

    for (;;) {
        pid_t d;
        while ((d = waitpid(-1, &st, WNOHANG)) > 0) {
            if (launcher > 0 && d == launcher) launcher = spawn(launch);
            else if (d == wpa)   wpa = -1;
            else if (d == dhc) {
                /* Exited on its own: -n and no lease, so the next start
                 * flips the mode. Our own kills clear dhc first and count
                 * (or deliberately do not count) themselves. */
                dhc = -1;
                if (vendor && access(UDHCPC_BOUND, F_OK) != 0)
                    dhcp_fails++;
            }
            else if (d == ntp)   ntp = netup ? spawn(ntpd) : -1;
        }

        /* The controller removed the mark: the trial passed. Up here because
         * the branches below `continue`, and this must run every turn. */
        if (netup && !confirmed && !trial_pending()) {
            if (restore_failed) {
                confirmed = 1;
                netlog("rollback: refusing boot confirmation after failed restore\n");
            } else {
                promote_good();
                if (bcb_mark_running_slot_successful() == 0) {
                    confirmed = 1;
                    if (was_trial)
                        netlog("trial: confirmed by the controller\n");
                    write_state(0);
                } else if (++bcb_tries >= 3) {
                    confirmed = 1;
                    netlog("bcb: giving up on slot confirmation after %d tries this boot\n",
                           bcb_tries);
                }
            }
        }

        /* No credentials yet: hold here rather than failing.
         *
         * This is the normal state during provisioning -- the wizard writes
         * WiFi over the USB console AFTER emOS is already running -- so the
         * boot waits at stage 11 until a conf appears and then carries on. A
         * supplicant started without one just exits and respawns for ever. */
        const char *conf = wpa_conf();
        if (!conf) {
            if (wpa > 0) { kill(wpa, SIGTERM); wpa = -1; }
            if (!said_noconf) {
                said_noconf = 1;
                netlog("no wifi conf yet (%s or %s) - waiting\n",
                       EMOS_WPA_CONF, ANDROID_WPA_CONF);
            }
            bootstep = 10; led_step();
            sleep(5);
            continue;
        }
        if (wpa < 0) {
            snprintf(cflag, sizeof cflag, "-c%s", conf);
            /* Re-read per start, not once: em-wifi can change which conf
             * wpa_conf() returns while this loop is running. */
            char ctrl[128];
            wpa_ctrl_dir(conf, ctrl, sizeof ctrl);
            snprintf(pflag, sizeof pflag, "-p%s", ctrl);
            netlog("wifi conf %s ctrl %s cli %s\n", conf, ctrl, reassoc[0]);
            wpa = spawn(supp);
            said_noconf = 0;
            nocarrier = 0;
        }

        /* No network this boot for three minutes, with a WiFi change still
         * unconfirmed: back to the network it replaced (wifi_undo). Once. */
        if (!netup && !undone && ++offline >= WIFI_UNDO_TURNS) {
            undone = 1;
            int u = wifi_undo(WIFI_PENDING, WIFI_BAK, WIFI_BAK_OLD,
                              EMOS_WPA_CONF, conf);
            if (u != 0)
                netlog("wifi: unconfirmed change, no network for %ds - "
                       "previous conf %s\n", WIFI_UNDO_TURNS * 5,
                       u > 0 ? "restored" : "restore FAILED");
            if (u > 0) {
                if (dhc > 0) kill(dhc, SIGTERM);
                kill(wpa, SIGTERM);              /* respawned on the restored conf */
                wpa = -1;
                sleep(5);
                continue;
            }
        }

        if (readint("/sys/class/net/wlan0/carrier") != 1) {
            nosusp_done = 0;
            /* Not a DHCP failure, so not counted: the next udhcpc keeps its
             * mode. dhcpcd (FireOS 5) is left to be reaped as before. */
            if (dhc > 0) {
                kill(dhc, SIGTERM);
                if (vendor)
                    dhc = -1;
            }
            if (nudges++ % 3 == 0)
                spawn(reassoc);
            bootstep = 10; led_step();           /* 11: associating.
                                                  * Pinned rather than
                                                  * incremented: this is a
                                                  * supervision loop and may
                                                  * run many times. */
            dry = 0;
            /* Credentials present and still no carrier: say so. A red head is
             * the only channel left when the network is the broken thing.
             * Once, and the loop keeps trying -- it is a clue, not a halt. */
            if (++nocarrier >= WIFI_FAIL_TURNS && !said_fail) {
                said_fail = 1;
                netlog("no carrier after %ds with %s - giving up quietly\n",
                       WIFI_FAIL_TURNS * 5, conf);
                led_fail();
            }
        } else {
            nudges = 0;
            nocarrier = 0;
            if (dhc < 0) {
                if (is_nand_board() && sdio && !nosusp_done
                    && access("/system/bin/iwpriv", X_OK) == 0) {
                    /* MT7668 SDIO on crumpet starts with suspend packet
                     * filtering active, which drops inbound IPv4 multicast
                     * (mDNS 224.0.0.251). Android's WifiNative sends
                     * SETSUSPENDMODE 0 on connect; run it once per association
                     * with a bounded timeout so DHCP/net_main cannot stall. */
                    char *nosusp[] = { "/system/bin/iwpriv", "wlan0",
                                       "driver", "SETSUSPENDMODE 0", NULL };
                    int nrc = run_wait_timeout(nosusp, 3000);
                    if (nrc == 0)
                        nosusp_done = 1;
                    else
                        netlog("wifi: SETSUSPENDMODE 0 failed rc=%d\n", nrc);
                }
                char **dhcp = dhcp_fos5;
                if (vendor) {
                    dhcp_bcast = dhcp_broadcast(dhcp_fails, dhcp_last);
                    dhcp = dhcp_bcast ? dhcp_fos6 : dhcp_fos6_ucast;
                    netlog("dhcp: udhcpc, %s replies (try %d)\n",
                           dhcp_bcast ? "broadcast" : "unicast", dhcp_fails + 1);
                    unlink(UDHCPC_BOUND);
                }
                dhc = spawn(dhcp);
                dry = 0;
            } else if (has_ip("wlan0")) {
                dry = 0;
                if (vendor && (dhcp_fails || dhcp_last != dhcp_bcast)
                    && access(UDHCPC_BOUND, F_OK) == 0) {
                    netlog("dhcp: bound with %s replies\n",
                           dhcp_bcast ? "broadcast" : "unicast");
                    dhcp_last = dhcp_bcast;
                    dhcp_fails = 0;
                }
                /* First address of this boot: DNS, then the clock.
                 *
                 * ntpd is CLIENT-ONLY and must stay that way — busybox ntpd
                 * serves time if given -l, and emOS listens on nothing. The
                 * device holds no inbound sockets at all (verified with
                 * netstat: zero TCP and zero UDP listeners), and every daemon
                 * added here has to preserve that.
                 *
                 * -q would set the clock once and exit, which loses it again
                 * on the next drift; -n keeps it in the foreground so the
                 * supervisor above owns its lifetime like everything else.
                 */
                if (!netup) {
                    netup = 1;
                    /* Fully up: the head comes home to the bottom, the ring
                     * fills from there to the top, brightens and fades. */
                    led_finish();
                    /* Ring handed back and the network is up: services that
                     * wait on the boot completing may now start. */
                    close(open("/run/net-up", O_WRONLY | O_CREAT, 0644));
                    /* The boot is confirmed: the device is reachable, which
                     * is the property that makes it fixable without hands.
                     * An image on trial waits for the controller instead —
                     * see the end of this loop. */
                    if (trial_pending()) {
                        was_trial = 1;
                        netlog("trial: network up, waiting for the controller\n");
                    } else if (restore_failed) {
                        confirmed = 1;
                        netlog("rollback: refusing boot confirmation after failed restore\n");
                    } else {
                        promote_good();
                        if (bcb_mark_running_slot_successful() == 0) {
                            confirmed = 1;
                            write_state(0);
                        } else if (++bcb_tries >= 3) {
                            confirmed = 1;
                            netlog("bcb: giving up on slot confirmation after %d tries this boot\n",
                                   bcb_tries);
                        }
                    }
                    update_resolv();
                    ntp = spawn(ntpd);
                }
                update_resolv();
            } else if (++dry >= 4) {
                /* Backstop for a client that neither binds nor exits. */
                kill(dhc, SIGTERM);
                dry = 0;
                if (vendor) {
                    dhcp_fails++;
                    dhc = -1;
                }
            }
        }
        sleep(5);
    }
}

static void rdstate(const char *tag)
{
    char st[64] = {0};
    int f = open(USBDIR "/state", O_RDONLY);
    /* Best effort: st starts zeroed, so a failed read logs "state=". */
    if (f >= 0) { (void)!read(f, st, sizeof st - 1); close(f); }
    for (char *c = st; *c; c++) if (*c == '\n') *c = 0;
    note("%s state=%s\n", tag, st);
}

/* Defined below, with the supervision machinery. */
static void svc_add(const char *name, char *const *argv, const char *req,
                    const char *after);
static void supervise(void);
static void ssh_main(void);

/* Run as anything other than PID 1, this binary is a small tool instead of an
 * init. It is the obvious place for the reboot: it is already static, already
 * in the ramdisk at a known path, and already owns the syscall — so a person
 * at the console types `/init recovery` and needs nothing pushed to the device.
 * That matters more than it sounds, because a device on emOS has no adb, so
 * "get a binary onto it" is the problem this avoids rather than solves.
 *
 * THE DISCRIMINATOR IS getpid(), NOT argc. The kernel can pass arguments to
 * init from the boot cmdline, so a device whose bootloader appended one would
 * take the tool path and never boot — a brick produced by an argument nobody
 * typed. PID 1 is what "am I the init" actually means.
 */
static int tool_boot_info(void)
{
    const char *dev = boot_dev_path();
    if (!dev || !dev[0]) {
        dprintf(2, "boot-info: could not resolve boot partition\n");
        return 1;
    }
    int fd = open(dev, O_RDONLY);
    if (fd < 0) {
        dprintf(2, "boot-info: open %s: %s\n", dev, strerror(errno));
        return 1;
    }
    struct mtd_info_user mi;
    int mtd = fd_is_mtd(fd, &mi);
    if (mtd < 0) {
        dprintf(2, "boot-info: cannot query device geometry for %s\n", dev);
        close(fd);
        return 1;
    }
    if (mtd == 1) {
        dprintf(1, "DEV=%s\nKIND=mtd\nSIZE=%u\nERASESIZE=%u\nWRITESIZE=%u\n",
                dev, mi.size, mi.erasesize, mi.writesize);
    } else {
        struct stat st;
        unsigned long long sz = 0;
        if (fstat(fd, &st) == 0 && S_ISREG(st.st_mode))
            sz = (unsigned long long)st.st_size;
        dprintf(1, "DEV=%s\nKIND=block\nSIZE=%llu\n", dev, sz);
    }
    close(fd);
    return 0;
}

static int tool_boot_read(const char *skip_s, const char *count_s)
{
    char *e1 = NULL, *e2 = NULL;
    long skip = strtol(skip_s, &e1, 10);
    long count = strtol(count_s, &e2, 10);
    if (!*skip_s || *e1 || !*count_s || *e2 || skip < 0 || count <= 0
        || skip > 65536 || count > 65536) {
        dprintf(2, "boot-read: invalid skip/count\n");
        return 1;
    }
    const char *dev = boot_dev_path();
    if (!dev || !dev[0]) {
        dprintf(2, "boot-read: could not resolve boot partition\n");
        return 1;
    }
    int fd = open(dev, O_RDONLY);
    if (fd < 0) {
        dprintf(2, "boot-read: open %s: %s\n", dev, strerror(errno));
        return 1;
    }
    int rc = boot_copy_to_fd(fd, 1, (off_t)skip * 2048, count * 2048);
    close(fd);
    return rc == 0 ? 0 : 1;
}

static int tool_boot_write(const char *src_path)
{
    int in = open(src_path, O_RDONLY);
    if (in < 0) {
        dprintf(2, "boot-write: open %s: %s\n", src_path, strerror(errno));
        return 1;
    }
    struct stat st;
    if (fstat(in, &st) != 0 || st.st_size < 4096
        || boot_image_len(in) != st.st_size) {
        dprintf(2, "boot-write: %s is not one complete Android boot image\n",
                src_path);
        close(in);
        return 1;
    }
    const char *dev = boot_dev_path();
    if (!dev || !dev[0]) {
        dprintf(2, "boot-write: could not resolve boot partition\n");
        close(in);
        return 1;
    }
    int out = open(dev, O_RDWR);
    if (out < 0) {
        dprintf(2, "boot-write: open %s: %s\n", dev, strerror(errno));
        close(in);
        return 1;
    }
    int rc = boot_write_from_fd(out, in, st.st_size);
    close(out);
    close(in);
    if (rc != 0) {
        dprintf(2, "boot-write: write or verify failed on %s\n", dev);
        return 1;
    }
    return 0;
}

/* ── Mode-3 / Provisioning MTD & Amazon rolling BCB helpers ───────────────────
 *
 * Used by the provisioning wizard when installing emOS onto an SLC NAND board
 * (crumpet) directly from Mode-3 FireOS Root-ADB over USB, with no
 * RAM recovery or TWRP needed. Strictly allowlisted to boot_a, boot_b and misc.
 */
static int mtd_read_exact(int fd, off_t off, unsigned char *buf, size_t len)
{
    size_t done = 0;
    while (done < len) {
        ssize_t n = pread(fd, buf + done, len - done, off + (off_t)done);
        if (n <= 0) {
            if (n < 0 && errno == EINTR)
                continue;
            return -1;
        }
        done += (size_t)n;
    }
    return 0;
}

static int bcb_rr_scan_buf(const unsigned char *blocks, unsigned erasesize,
                           const int *is_bad, int nblocks,
                           int *chosen_out, int *valid, int *spare_out)
{
    int chosen = -1, spare = -1;
    for (int i = 0; i < nblocks; i++) {
        valid[i] = 0;
        if (is_bad[i])
            continue;
        const unsigned char *b = blocks + (size_t)i * erasesize;
        if (erasesize >= 0x370 && memcmp(b + 0x360, "\0ABB\1", 5) == 0) {
            valid[i] = 1;
            if (chosen < 0)
                chosen = i;
        } else {
            size_t j = 0;
            while (j < erasesize && b[j] == 0xff)
                j++;
            if (j == erasesize && (spare < 0 || (chosen >= 0 && i > chosen && spare < chosen)))
                spare = i;
        }
    }
    *chosen_out = chosen;
    *spare_out = spare;
    return chosen >= 0 ? 0 : -1;
}

static void bcb_apply_activate(unsigned char *record, int slot_idx)
{
    unsigned char *sel = record + 0x365 + slot_idx;
    unsigned char *oth = record + 0x365 + (1 - slot_idx);
    *sel = 0x7f;
    if ((*oth & 0x0f) == 0x0f)
        *oth = (unsigned char)((*oth & 0xf0) | 14);
}

/* Mark `slot_idx` successful in the Amazon rolling BCB (`0x80 | prio`).
 * Returns 0 if already marked successful (zero flash writes needed), 1 if
 * updated and needs commit, or -1 if the slot has priority 0. */
static int bcb_apply_success(unsigned char *record, int slot_idx)
{
    unsigned char *sel = record + 0x365 + slot_idx;
    unsigned prio = *sel & 0x0f;
    if (prio == 0)
        return -1;
    if ((*sel & 0x80) != 0)
        return 0;
    *sel = (unsigned char)(prio | 0x80);
    return 1;
}

/* Reset `slot_idx` to unconfirmed trial state (`0x7f`: prio 15, 7 tries,
 * successful=0) before an in-place NAND write, ONLY if the other slot is
 * boot-eligible (priority > 0 and either marked successful or tries > 0).
 * Returns -1 if fallback is not boot-eligible, 0 if already `0x7f`, else 1. */
static int bcb_apply_unconfirm(unsigned char *record, int slot_idx)
{
    unsigned char oth = record[0x365 + (1 - slot_idx)];
    unsigned oprio = oth & 0x0f;
    if (oprio == 0 || ((oth & 0x80) == 0 && ((oth >> 4) & 0x07) == 0))
        return -1;
    unsigned char orig_a = record[0x365], orig_b = record[0x366];
    bcb_apply_activate(record, slot_idx);
    return (record[0x365] != orig_a || record[0x366] != orig_b) ? 1 : 0;
}

static int bcb_page_is_ff(const unsigned char *p, size_t len)
{
    for (size_t i = 0; i < len; i++)
        if (p[i] != 0xff)
            return 0;
    return 1;
}

static int bcb_page_is_zero_or_ff(const unsigned char *p, size_t len)
{
    for (size_t i = 0; i < len; i++)
        if (p[i] != 0x00 && p[i] != 0xff)
            return 0;
    return 1;
}

static char bcb_last_err[128];

/* Commit an updated BCB eraseblock `rec` to `spare`, verify the full
 * eraseblock + ECC, and only then retire `valid[]` block(s).
 *
 * If pages 1..N contain only 0x00/0xFF padding (standard stock Crumpet misc
 * blocks zero-fill pages 1..63, while the signed preloader leaves them 0xFF),
 * normalize them to 0xFF so the entire BCB lands in a single atomic 4 KiB
 * page-0 NAND write. If real non-zero payload exists past page 0, program
 * pages 0..last_non_ff in strictly ascending SLC NAND order and refuse
 * wraparound (`spare < chosen`) so a partial multi-page write in block 0 can
 * never shadow a valid record at a higher block index.
 *
 * Returns 0 on success, -1 if write/verify failed and `spare` was cleanly
 * erased, -2 if new block verified but retiring an old block failed, or -3 if
 * write/verify failed AND cleaning up `spare` also failed. */
static int bcb_commit_fd(int fd, const struct mtd_info_user *mi,
                         unsigned char *rec, int chosen, int spare,
                         const int *valid, unsigned char *verify)
{
    bcb_last_err[0] = '\0';

    /* Trim all-0x00/0xFF tail pages past page 0 to 0xFF (matches preloader). */
    if (mi->erasesize > mi->writesize
        && bcb_page_is_zero_or_ff(rec + mi->writesize,
                                  mi->erasesize - mi->writesize))
        memset(rec + mi->writesize, 0xff, mi->erasesize - mi->writesize);

    /* Find the highest non-0xff page and write strictly sequentially from 0. */
    size_t write_end = 0;
    for (size_t off = mi->erasesize; off >= mi->writesize; off -= mi->writesize) {
        if (!bcb_page_is_ff(rec + off - mi->writesize, mi->writesize)) {
            write_end = off;
            break;
        }
    }
    if (chosen >= 0 && spare < chosen && write_end > mi->writesize) {
        snprintf(bcb_last_err, sizeof bcb_last_err,
                 "refusing multi-page wraparound (%zu bytes)", write_end);
        return -1;
    }

    uint32_t spare_off = (uint32_t)spare * mi->erasesize;
    struct erase_info_user ei = { .start = spare_off, .length = mi->erasesize };
    errno = 0;
    int rc = MTD_IOCTL(fd, MEMERASE, &ei);
    if (rc != 0)
        snprintf(bcb_last_err, sizeof bcb_last_err,
                 "erase off=0x%x errno=%d", spare_off, errno);

    for (size_t off = 0; rc == 0 && off < write_end; off += mi->writesize) {
        errno = 0;
        ssize_t w = MTD_PWRITE(fd, rec + off, mi->writesize,
                               (off_t)(spare_off + off));
        if (w != (ssize_t)mi->writesize) {
            rc = -1;
            snprintf(bcb_last_err, sizeof bcb_last_err,
                     "write off=0x%zx wrote=%zd/%u errno=%d",
                     off, w, mi->writesize, errno);
        }
    }

    struct mtd_ecc_stats ecc_before = {0}, ecc_after = {0};
    int have_ecc = (MTD_IOCTL(fd, ECCGETSTATS, &ecc_before) == 0);
    if (rc == 0) {
        errno = 0;
        if (mtd_read_exact(fd, (off_t)spare_off, verify, mi->erasesize) != 0) {
            rc = -1;
            snprintf(bcb_last_err, sizeof bcb_last_err,
                     "readback errno=%d", errno);
        } else if (memcmp(verify, rec, mi->erasesize) != 0) {
            size_t bad = 0;
            while (bad < mi->erasesize && verify[bad] == rec[bad])
                bad++;
            rc = -1;
            snprintf(bcb_last_err, sizeof bcb_last_err,
                     "verify mismatch off=0x%zx got=0x%02x want=0x%02x",
                     bad, verify[bad], rec[bad]);
        } else if (have_ecc) {
            errno = 0;
            if (MTD_IOCTL(fd, ECCGETSTATS, &ecc_after) != 0) {
                rc = -1;
                snprintf(bcb_last_err, sizeof bcb_last_err,
                         "ecc ioctl errno=%d", errno);
            } else if (ecc_after.failed > ecc_before.failed) {
                rc = -1;
                snprintf(bcb_last_err, sizeof bcb_last_err,
                         "ecc failed=%u->%u", ecc_before.failed, ecc_after.failed);
            }
        }
    }

    if (rc != 0) {
        /* Clean up partial spare write and verify page 0 is erased again. */
        unsigned char p0[4096];
        if (MTD_IOCTL(fd, MEMERASE, &ei) != 0
            || mtd_read_exact(fd, (off_t)spare_off, p0, sizeof p0) != 0
            || !bcb_page_is_ff(p0, sizeof p0))
            return -3;
        return -1;
    }

    /* New block verified on flash: retire old valid block(s) from highest
     * index down so a stale duplicate never outlives a lower block. */
    memset(verify, 0xff, mi->writesize);
    unsigned char p0[4096];
    for (int i = 7; i >= 0; i--) {
        if (!valid[i])
            continue;
        uint32_t old_off = (uint32_t)i * mi->erasesize;
        struct erase_info_user oei = { .start = old_off, .length = mi->erasesize };
        if (MTD_IOCTL(fd, MEMERASE, &oei) != 0
            || mtd_read_exact(fd, (off_t)old_off, p0, sizeof p0) != 0
            || memcmp(p0, verify, sizeof p0) != 0)
            return -2;
    }
    return 0;
}

static int bcb_exec(enum bcb_op op, int slot_idx, int quiet)
{
    bcb_last_err[0] = '\0';
    char dev[32] = {0};
    if (mtd_find_by_name(PROCMTD, "misc", dev, sizeof dev, NULL, NULL) != 0) {
        if (!quiet) dprintf(2, "bcb: misc not found in %s\n", PROCMTD);
        return 1;
    }
    int mutating = (op != BCB_STATUS);
    int fd = open(dev, mutating ? O_RDWR : O_RDONLY);
    if (fd < 0) {
        if (!quiet) dprintf(2, "bcb: open %s: %s\n", dev, strerror(errno));
        return 1;
    }
    /* Serialize concurrent mutating BCB writers (e.g. net_main vs OTA shell). */
    if (mutating) {
        int lrc;
        do {
            lrc = flock(fd, LOCK_EX);
        } while (lrc != 0 && errno == EINTR);
        if (lrc != 0 && errno != ENOSYS && errno != EOPNOTSUPP) {
            if (!quiet) dprintf(2, "bcb: lock %s: %s\n", dev, strerror(errno));
            close(fd);
            return 1;
        }
    }
    struct mtd_info_user mi;
    if (fd_is_mtd(fd, &mi) != 1 || mi.size != 2097152u
        || mi.erasesize != 262144u || mi.writesize != 4096u) {
        if (!quiet) dprintf(2, "bcb: unexpected misc MTD geometry\n");
        close(fd);
        return 1;
    }
    unsigned char *blocks = malloc(mi.size);
    unsigned char *verify = malloc(mi.erasesize);
    if (!blocks || !verify) {
        free(blocks);
        free(verify);
        close(fd);
        return 1;
    }
    /* Scan each block independently, distinguishing confirmed factory/runtime
     * bad blocks from unreadable/ECC-error blocks: a torn spare above `chosen`
     * can be skipped, while an unreadable block BELOW `chosen` could hide an
     * authoritative earlier BCB record and must block mutations. */
    int is_bad[8] = {0}, unreadable[8] = {0}, valid[8] = {0}, chosen = -1, spare = -1;
    for (int i = 0; i < 8; i++) {
        loff_t bb = (loff_t)i * mi.erasesize;
        int bad = MTD_IOCTL(fd, MEMGETBADBLOCK, &bb);
        if (bad > 0) {
            is_bad[i] = 1;
            continue;
        }
        if (bad < 0) {
            is_bad[i] = 1;
            unreadable[i] = 1;
            continue;
        }
        struct mtd_ecc_stats ecc_before = {0}, ecc_after = {0};
        int have_ecc = (MTD_IOCTL(fd, ECCGETSTATS, &ecc_before) == 0);
        if (mtd_read_exact(fd, (off_t)bb,
                blocks + (size_t)i * mi.erasesize, mi.erasesize) != 0
            || (have_ecc && (MTD_IOCTL(fd, ECCGETSTATS, &ecc_after) != 0
                             || ecc_after.failed > ecc_before.failed))) {
            is_bad[i] = 1;
            unreadable[i] = 1;
        }
    }
    if (bcb_rr_scan_buf(blocks, mi.erasesize, is_bad, 8,
                        &chosen, valid, &spare) != 0) {
        if (!quiet) dprintf(2, "bcb: no valid Amazon RR BCB found in %s\n", dev);
        free(blocks);
        free(verify);
        close(fd);
        return 1;
    }
    if (mutating) {
        for (int i = 0; i < chosen; i++) {
            if (unreadable[i]) {
                snprintf(bcb_last_err, sizeof bcb_last_err,
                         "unreadable block %d below chosen block %d", i, chosen);
                if (!quiet)
                    dprintf(2, "bcb: refusing mutation (%s)\n", bcb_last_err);
                free(blocks);
                free(verify);
                close(fd);
                return 1;
            }
        }
    }
    int valid_count = 0;
    for (int i = 0; i < 8; i++)
        valid_count += valid[i] ? 1 : 0;

    unsigned char *rec = blocks + (size_t)chosen * mi.erasesize;
    if (op == BCB_STATUS) {
        unsigned pa = rec[0x365] & 0x0f, pb = rec[0x366] & 0x0f;
        const char *act = pb > pa ? "b" : "a";
        if (!quiet)
            dprintf(1, "record_block=%d slot_a=%02x slot_b=%02x active=%s valid_count=%d\n",
                    chosen, rec[0x365], rec[0x366], act, valid_count);
        free(blocks);
        free(verify);
        close(fd);
        return 0;
    }
    /* Allow valid_count >= 1: an interrupted prior commit can leave two valid
     * blocks, and bcb_commit_fd() retires every old valid block so mutating
     * self-heals back to valid_count == 1. */
    int changed = 1;
    if (op == BCB_ACTIVATE) {
        bcb_apply_activate(rec, slot_idx);
    } else if (op == BCB_SUCCESS) {
        changed = bcb_apply_success(rec, slot_idx);
        if (changed < 0) {
            if (!quiet) dprintf(2, "bcb: refusing to mark priority-0 slot %c successful\n",
                                slot_idx ? 'b' : 'a');
            free(blocks);
            free(verify);
            close(fd);
            return 1;
        }
        if (changed == 0 && valid_count == 1) {
            unsigned pa = rec[0x365] & 0x0f, pb = rec[0x366] & 0x0f;
            const char *act = pb > pa ? "b" : "a";
            if (!quiet)
                dprintf(1, "OK unchanged record_block=%d slot_a=%02x slot_b=%02x active=%s\n",
                        chosen, rec[0x365], rec[0x366], act);
            free(blocks);
            free(verify);
            close(fd);
            return 0;
        }
    } else if (op == BCB_UNCONFIRM) {
        changed = bcb_apply_unconfirm(rec, slot_idx);
        if (changed < 0) {
            if (!quiet)
                dprintf(2, "bcb: refusing unconfirm — fallback slot %c is not boot-eligible (0x%02x)\n",
                        slot_idx ? 'a' : 'b', rec[0x365 + (1 - slot_idx)]);
            free(blocks);
            free(verify);
            close(fd);
            return 1;
        }
        if (changed == 0 && valid_count == 1) {
            unsigned pa = rec[0x365] & 0x0f, pb = rec[0x366] & 0x0f;
            const char *act = pb > pa ? "b" : "a";
            if (!quiet)
                dprintf(1, "OK unchanged record_block=%d slot_a=%02x slot_b=%02x active=%s\n",
                        chosen, rec[0x365], rec[0x366], act);
            free(blocks);
            free(verify);
            close(fd);
            return 0;
        }
    }
    if (spare < 0) {
        if (!quiet) dprintf(2, "bcb: no erased good spare block in misc\n");
        free(blocks);
        free(verify);
        close(fd);
        return 1;
    }
    int crc = bcb_commit_fd(fd, &mi, rec, chosen, spare, valid, verify);
    if (crc == -1 || crc == -3) {
        if (!quiet)
            dprintf(2,
                    crc == -3
                    ? "bcb: failed on block %d (%s) AND cleanup erase failed; spare may hold a valid record\n"
                    : "bcb: failed to write/verify new record on block %d (%s); old retained\n",
                    spare, bcb_last_err[0] ? bcb_last_err : "unknown");
        free(blocks);
        free(verify);
        close(fd);
        return 1;
    }
    if (crc == -2) {
        if (!quiet) dprintf(2, "bcb: warning: failed to retire old block after committing block %d\n",
                            spare);
        free(blocks);
        free(verify);
        close(fd);
        return 1;
    }
    unsigned pa = rec[0x365] & 0x0f, pb = rec[0x366] & 0x0f;
    const char *act = pb > pa ? "b" : "a";
    if (!quiet)
        dprintf(1, "OK record_block=%d slot_a=%02x slot_b=%02x active=%s\n",
                spare, rec[0x365], rec[0x366], act);
    free(blocks);
    free(verify);
    close(fd);
    return 0;
}

static int bcb_mark_running_slot_successful(void)
{
    if (!is_nand_board())
        return 0;
    int slot = read_booted_slot();
    if (slot < 0) {
        netlog("bcb: unknown booted slot, cannot mark successful\n");
        return -1;
    }
    int rc = bcb_exec(BCB_SUCCESS, slot, 1);
    if (rc != 0 && bcb_last_err[0])
        netlog("bcb: mark slot %c successful rc=%d (%s)\n",
               slot ? 'b' : 'a', rc, bcb_last_err);
    else
        netlog("bcb: mark slot %c successful rc=%d\n", slot ? 'b' : 'a', rc);
    return rc;
}

static int tool_mtd_read(const char *part_name, const char *out_path,
                         const char *exact_len_s)
{
    if (strcmp(part_name, "boot_a") != 0 && strcmp(part_name, "boot_b") != 0) {
        dprintf(2, "mtd-read: only boot_a or boot_b allowed\n");
        return 1;
    }
    char dev[32] = {0};
    if (mtd_find_by_name(PROCMTD, part_name, dev, sizeof dev, NULL, NULL) != 0) {
        dprintf(2, "mtd-read: %s not found in %s\n", part_name, PROCMTD);
        return 1;
    }
    int in = open(dev, O_RDONLY);
    if (in < 0) {
        dprintf(2, "mtd-read: open %s: %s\n", dev, strerror(errno));
        return 1;
    }
    struct mtd_info_user mi;
    if (fd_is_mtd(in, &mi) != 1) {
        dprintf(2, "mtd-read: %s is not an MTD device\n", dev);
        close(in);
        return 1;
    }
    long img_len = boot_image_len(in);
    if (img_len < 4096) {
        dprintf(2, "mtd-read: %s (%s) does not hold an Android boot image\n",
                part_name, dev);
        close(in);
        return 1;
    }
    long len = img_len;
    if (exact_len_s) {
        char *end = NULL;
        errno = 0;
        long req = strtol(exact_len_s, &end, 10);
        if (errno != 0 || !*exact_len_s || *end
            || req < img_len || req > img_len + 4096) {
            dprintf(2, "mtd-read: invalid exact length %s (image %ld)\n",
                    exact_len_s, img_len);
            close(in);
            return 1;
        }
        len = req;
    } else {
        /* Preserve an appended Amazon/AVB DER signature block (<= 4096 bytes)
         * when escrowing a stock signed boot image. Fail closed if probing
         * past img_len hits a read/ECC error rather than silently truncating. */
        if ((unsigned long long)img_len + 4096ULL <= mi.size) {
            unsigned char sig[2];
            if (boot_pread_fd(in, (off_t)img_len, sig, sizeof sig) != (ssize_t)sizeof sig) {
                dprintf(2, "mtd-read: failed probing signature tail on %s\n", dev);
                close(in);
                return 1;
            }
            if (sig[0] == 0x30 && sig[1] == 0x82)
                len = img_len + 4096;
        }
    }
    int out = open(out_path, O_WRONLY | O_CREAT | O_TRUNC, 0644);
    if (out < 0) {
        dprintf(2, "mtd-read: open %s: %s\n", out_path, strerror(errno));
        close(in);
        return 1;
    }
    int rc = boot_copy_to_fd(in, out, 0, len);
    if (rc == 0 && fsync(out) != 0)
        rc = -1;
    if (close(out) != 0)
        rc = -1;
    close(in);
    if (rc != 0) {
        unlink(out_path);
        dprintf(2, "mtd-read: read failed on %s\n", dev);
        return 1;
    }
    dprintf(1, "OK dev=%s bytes=%ld\n", dev, len);
    return 0;
}

static int tool_mtd_write(const char *part_name, const char *src_path)
{
    if (strcmp(part_name, "boot_a") != 0 && strcmp(part_name, "boot_b") != 0) {
        dprintf(2, "mtd-write: only boot_a or boot_b allowed\n");
        return 1;
    }
    /* Safety lock: never overwrite the currently booted slot via --mtd-write.
     * In-place emOS OTA uses --boot-write instead. */
    int slot = read_booted_slot();
    if (slot < 0) {
        dprintf(2, "mtd-write: cannot determine active slot from %s\n",
                PROCCMDLINE);
        return 1;
    }
    const char *booted = slot == 1 ? "boot_b" : "boot_a";
    if (strcmp(part_name, booted) == 0) {
        dprintf(2, "mtd-write: refusing to overwrite currently booted slot %s\n",
                booted);
        return 1;
    }
    int in = open(src_path, O_RDONLY);
    if (in < 0) {
        dprintf(2, "mtd-write: open %s: %s\n", src_path, strerror(errno));
        return 1;
    }
    struct stat st;
    long img_len = (fstat(in, &st) == 0 && st.st_size >= 4096)
                   ? boot_image_len(in) : -1;
    /* Allow an exact Android boot image or one with an appended vendor
     * signature block (<= 4096 bytes) when restoring a stock backup. */
    if (img_len < 4096 || st.st_size < img_len || st.st_size > img_len + 4096) {
        dprintf(2, "mtd-write: %s is not one complete Android boot image\n",
                src_path);
        close(in);
        return 1;
    }
    char dev[32] = {0};
    if (mtd_find_by_name(PROCMTD, part_name, dev, sizeof dev, NULL, NULL) != 0) {
        dprintf(2, "mtd-write: %s not found in %s\n", part_name, PROCMTD);
        close(in);
        return 1;
    }
    int out = open(dev, O_RDWR);
    if (out < 0) {
        dprintf(2, "mtd-write: open %s: %s\n", dev, strerror(errno));
        close(in);
        return 1;
    }
    struct mtd_info_user mi;
    if (fd_is_mtd(out, &mi) != 1) {
        dprintf(2, "mtd-write: %s is not an MTD device\n", dev);
        close(out);
        close(in);
        return 1;
    }
    int rc = boot_write_from_fd(out, in, (long)st.st_size);
    close(out);
    close(in);
    if (rc != 0) {
        dprintf(2, "mtd-write: write or verify failed on %s\n", dev);
        return 1;
    }
    dprintf(1, "OK dev=%s bytes=%ld\n", dev, (long)st.st_size);
    return 0;
}

/* Bad-block-safe inspection of boot_a and boot_b for the provisioning wizard. */
static int tool_mtd_slot_info(void)
{
    static const char *const names[2] = { "boot_a", "boot_b" };
    static const char slots[2] = { 'a', 'b' };
    for (int i = 0; i < 2; i++) {
        char dev[32] = {0};
        unsigned long sz = 0;
        if (mtd_find_by_name(PROCMTD, names[i], dev, sizeof dev, &sz, NULL) != 0) {
            dprintf(1, "SLOT %c absent\n", slots[i]);
            continue;
        }
        dprintf(1, "MTD_SIZE %c %lu\n", slots[i], sz);
        int fd = open(dev, O_RDONLY);
        if (fd < 0) {
            dprintf(1, "SLOT %c unreadable %s\n", slots[i], dev);
            continue;
        }
        struct mtd_info_user mi;
        unsigned char hdr[576];
        if (fd_is_mtd(fd, &mi) != 1
            || boot_pread_fd(fd, 0, hdr, sizeof hdr) != (ssize_t)sizeof hdr) {
            close(fd);
            dprintf(1, "SLOT %c unreadable %s\n", slots[i], dev);
            continue;
        }
        close(fd);
        if (memcmp(hdr, "ANDROID!", 8) != 0) {
            dprintf(1, "SLOT %c empty %s\n", slots[i], dev);
            continue;
        }
        char cmd[513];
        memcpy(cmd, hdr + 64, 512);
        cmd[512] = 0;
        int ours = strstr(cmd, "emos.system=") != NULL
                || strstr(cmd, "ramoops.mem_address=0x44400000") != NULL
                || strstr(cmd, "initrd=0x44000000,") != NULL;
        dprintf(1, "SLOT %c %s %s\n", slots[i], ours ? "ours" : "stock", dev);
    }
    return 0;
}

/* Find UBI volume named `vol_name` (e.g. "system_b") in /sys/class/ubi. */
static int ubi_find_volume(const char *vol_name, unsigned *ubi_num, unsigned *vol_id)
{
    DIR *d = opendir("/sys/class/ubi");
    if (!d)
        return -1;
    struct dirent *de;
    int found = -1;
    while ((de = readdir(d))) {
        unsigned u = 0, v = 0;
        if (sscanf(de->d_name, "ubi%u_%u", &u, &v) != 2)
            continue;
        char path[320], buf[64] = {0};
        snprintf(path, sizeof path, "/sys/class/ubi/%s/name", de->d_name);
        int fd = open(path, O_RDONLY);
        if (fd < 0)
            continue;
        ssize_t n = read(fd, buf, sizeof buf - 1);
        close(fd);
        if (n <= 0)
            continue;
        buf[n] = 0;
        buf[strcspn(buf, "\r\n")] = 0;
        if (strcmp(buf, vol_name) == 0) {
            *ubi_num = u;
            *vol_id = v;
            found = 0;
            break;
        }
    }
    closedir(d);
    return found;
}

static void check_system_prop(const char *prop_path, const char *key,
                              char *out, size_t outsz)
{
    out[0] = 0;
    FILE *f = fopen(prop_path, "r");
    if (!f)
        return;
    char line[256];
    size_t klen = strlen(key);
    while (fgets(line, sizeof line, f)) {
        if (strncmp(line, key, klen) == 0 && line[klen] == '=') {
            char *v = line + klen + 1;
            v[strcspn(v, "\r\n")] = 0;
            snprintf(out, outsz, "%s", v);
            break;
        }
    }
    fclose(f);
}

/* Read-only validation of crumpet's UBI SquashFS system_a or system_b volume.
 * When the requested slot is the currently booted slot, inspects /system
 * directly; when it is the inactive target slot, temporarily attaches a
 * read-only ubiblock, mounts SquashFS read-only on a private dir, reads
 * build.prop + required files, and cleanly unmounts and removes any resources
 * it created. */
static int tool_check_system(const char *slot_arg, int nfiles, char **files)
{
    if (!slot_arg || (strcmp(slot_arg, "a") != 0 && strcmp(slot_arg, "b") != 0)) {
        dprintf(2, "check-system: expected slot a or b\n");
        return 1;
    }
    static char *default_files[] = {
        "bin/sh",
        "bin/linker",
        "lib/modules/wlan_mt76x8_sdio_prealloc.ko",
        "lib/modules/wlan_mt76x8_sdio.ko",
    };
    if (nfiles <= 0) {
        files = default_files;
        nfiles = (int)(sizeof default_files / sizeof default_files[0]);
    }

    char x = slot_arg[0];
    int want = (x == 'b') ? 1 : 0;
    int booted = read_booted_slot();

    char mnt[96] = {0};
    char tmp_blk[96] = {0};
    char ubi_dev[64] = {0};
    int did_mount = 0, created_ubiblk = 0;
    const char *root = NULL;

    if (booted == want && access("/system/build.prop", R_OK) == 0) {
        dprintf(1, "SYS_%c_node=/system\n", x);
        dprintf(1, "SYS_%c_mount=ok\n", x);
        dprintf(1, "SYS_%c_layout=nested\n", x);
        root = "/system";
    } else {
        char vol_name[16];
        snprintf(vol_name, sizeof vol_name, "system_%c", x);
        unsigned u = 0, v = 0;
        if (ubi_find_volume(vol_name, &u, &v) != 0) {
            dprintf(1, "SYS_%c_node=\n", x);
            return 0;
        }
        snprintf(ubi_dev, sizeof ubi_dev, "/dev/ubi%u_%u", u, v);
        char blk[96] = {0};
        char cand1[64], cand2[64];
        snprintf(cand1, sizeof cand1, "/dev/block/ubiblock%u_%u", u, v);
        snprintf(cand2, sizeof cand2, "/dev/ubiblock%u_%u", u, v);
        if (access(cand1, F_OK) == 0) {
            snprintf(blk, sizeof blk, "%s", cand1);
        } else if (access(cand2, F_OK) == 0) {
            snprintf(blk, sizeof blk, "%s", cand2);
        } else {
            int ufd = open(ubi_dev, O_RDONLY);
            if (ufd < 0) {
                dprintf(1, "SYS_%c_node=%s\nSYS_%c_mount=fail\n", x, ubi_dev, x);
                return 0;
            }
            struct ubi_blkcreate_req bcreq;
            memset(&bcreq, 0, sizeof bcreq);
            if (ioctl(ufd, UBI_IOCVOLCRBLK, &bcreq) == 0) {
                created_ubiblk = 1;
            } else if (errno != EEXIST) {
                close(ufd);
                dprintf(1, "SYS_%c_node=%s\nSYS_%c_mount=fail\n", x, ubi_dev, x);
                return 0;
            }
            close(ufd);
            /* On Mode-3 Android /data/local/tmp exists; on emOS /tmp exists. */
            const char *tmpdir = access("/data/local/tmp", W_OK) == 0
                               ? "/data/local/tmp" : "/tmp";
            for (int tries = 0; tries < 20; tries++) {
                if (access(cand1, F_OK) == 0) {
                    snprintf(blk, sizeof blk, "%s", cand1);
                    break;
                }
                if (access(cand2, F_OK) == 0) {
                    snprintf(blk, sizeof blk, "%s", cand2);
                    break;
                }
                usleep(50000);
            }
            if (!blk[0]) {
                /* Fallback when ueventd is absent (emOS) or skips ubiblock:
                 * read major:minor from /sys/block/ubiblockU_V/dev and create
                 * a private temporary block node. */
                char devsys[96], mm[32] = {0};
                snprintf(devsys, sizeof devsys, "/sys/block/ubiblock%u_%u/dev", u, v);
                int dfd = open(devsys, O_RDONLY);
                if (dfd >= 0) {
                    ssize_t dn = read(dfd, mm, sizeof mm - 1);
                    close(dfd);
                    unsigned maj = 0, min = 0;
                    if (dn > 0 && sscanf(mm, "%u:%u", &maj, &min) == 2) {
                        snprintf(tmp_blk, sizeof tmp_blk,
                                 "%s/em_ubiblk_%u_%u_%ld",
                                 tmpdir, u, v, (long)getpid());
                        unlink(tmp_blk);
                        if (mknod(tmp_blk, S_IFBLK | 0600, makedev(maj, min)) == 0)
                            snprintf(blk, sizeof blk, "%s", tmp_blk);
                        else
                            tmp_blk[0] = 0;
                    }
                }
            }
        }
        dprintf(1, "SYS_%c_node=%s\n", x, blk[0] ? blk : cand1);
        if (!blk[0]) {
            dprintf(1, "SYS_%c_mount=fail\n", x);
            goto cleanup;
        }
        const char *mntbase = access("/data/local/tmp", W_OK) == 0
                            ? "/data/local/tmp" : "/tmp";
        snprintf(mnt, sizeof mnt, "%s/em_syschk_%c_%ld",
                 mntbase, x, (long)getpid());
        mkdir(mnt, 0700);
        if (mount(blk, mnt, "squashfs", MS_RDONLY, NULL) != 0) {
            dprintf(1, "SYS_%c_mount=fail\n", x);
            rmdir(mnt);
            mnt[0] = 0;
            goto cleanup;
        }
        did_mount = 1;
        dprintf(1, "SYS_%c_mount=ok\n", x);
        char nested_bp[160], root_bp[160];
        snprintf(nested_bp, sizeof nested_bp, "%s/system/build.prop", mnt);
        snprintf(root_bp, sizeof root_bp, "%s/build.prop", mnt);
        static char nested_root[128];
        if (access(nested_bp, R_OK) == 0) {
            dprintf(1, "SYS_%c_layout=nested\n", x);
            snprintf(nested_root, sizeof nested_root, "%s/system", mnt);
            root = nested_root;
        } else if (access(root_bp, R_OK) == 0) {
            dprintf(1, "SYS_%c_layout=root\n", x);
            root = mnt;
        } else {
            dprintf(1, "SYS_%c_layout=none\n", x);
            root = mnt;
        }
    }

    if (root) {
        char bp[192], val[128];
        snprintf(bp, sizeof bp, "%s/build.prop", root);
        check_system_prop(bp, "ro.build.version.release", val, sizeof val);
        dprintf(1, "SYS_%c_release=%s\n", x, val);
        check_system_prop(bp, "ro.build.version.name", val, sizeof val);
        dprintf(1, "SYS_%c_name=%s\n", x, val);
        check_system_prop(bp, "ro.build.version.incremental", val, sizeof val);
        dprintf(1, "SYS_%c_incremental=%s\n", x, val);
        for (int i = 0; i < nfiles; i++) {
            const char *f = files[i];
            if (!f || !f[0] || f[0] == '/' || strstr(f, ".."))
                continue;
            char fp[256];
            struct stat st;
            snprintf(fp, sizeof fp, "%s/%s", root, f);
            int ok = (stat(fp, &st) == 0 && st.st_size > 0);
            dprintf(1, "FILE_%c %s %s\n", x, f, ok ? "yes" : "no");
        }
    }

cleanup:
    if (did_mount && mnt[0]) {
        if (umount(mnt) != 0)
            umount2(mnt, MNT_DETACH);
        rmdir(mnt);
    }
    if (tmp_blk[0])
        unlink(tmp_blk);
    if (created_ubiblk && ubi_dev[0]) {
        int ufd = open(ubi_dev, O_RDONLY);
        if (ufd >= 0) {
            (void)ioctl(ufd, UBI_IOCVOLRMBLK, NULL);
            close(ufd);
        }
    }
    return 0;
}

static int tool_bcb_arg(enum bcb_op op, const char *slot_arg)
{
    int slot_idx = -1;
    if (op == BCB_ACTIVATE) {
        if (!slot_arg) {
            dprintf(2, "bcb: expected slot a or b\n");
            return 1;
        }
        if (!strcmp(slot_arg, "a"))
            slot_idx = 0;
        else if (!strcmp(slot_arg, "b"))
            slot_idx = 1;
        else {
            dprintf(2, "bcb: expected slot a or b\n");
            return 1;
        }
    } else if (op == BCB_SUCCESS || op == BCB_UNCONFIRM) {
        slot_idx = read_booted_slot();
        if (slot_idx < 0) {
            dprintf(2, "bcb: cannot determine active slot from %s\n", PROCCMDLINE);
            return 1;
        }
    }
    return bcb_exec(op, slot_idx, 0);
}

static int tool_main(int argc, char **argv)
{
    if (argc > 1 && (!strcmp(argv[1], "-h") || !strcmp(argv[1], "--help"))) {
        dprintf(1, "usage: %s [mode]    (default: recovery)\n"
                   "       %s --boot-info\n"
                   "       %s --boot-read <skip_2k> <count_2k>\n"
                   "       %s --boot-write <boot.img>\n"
                   "       %s --mtd-read <boot_a|boot_b> <out.img> [bytes]\n"
                   "       %s --mtd-write <boot_a|boot_b> <in.img>\n"
                   "       %s --mtd-slot-info\n"
                   "       %s --check-system <a|b> [relpath...]\n"
                   "       %s --bcb-status\n"
                   "       %s --bcb-activate <a|b>\n"
                   "       %s --bcb-success\n"
                   "       %s --bcb-unconfirm\n"
                   "reboots into the named boot mode; \"recovery\" is TWRP\n",
                argv[0], argv[0], argv[0], argv[0],
                argv[0], argv[0], argv[0], argv[0],
                argv[0], argv[0], argv[0], argv[0]);
        return 0;
    }
    if (argc == 2 && !strcmp(argv[1], "--boot-info"))
        return tool_boot_info();
    if (argc == 4 && !strcmp(argv[1], "--boot-read"))
        return tool_boot_read(argv[2], argv[3]);
    if (argc == 3 && !strcmp(argv[1], "--boot-write"))
        return tool_boot_write(argv[2]);
    if ((argc == 4 || argc == 5) && !strcmp(argv[1], "--mtd-read"))
        return tool_mtd_read(argv[2], argv[3], argc == 5 ? argv[4] : NULL);
    if (argc == 4 && !strcmp(argv[1], "--mtd-write"))
        return tool_mtd_write(argv[2], argv[3]);
    if (argc == 2 && !strcmp(argv[1], "--mtd-slot-info"))
        return tool_mtd_slot_info();
    if (argc >= 3 && !strcmp(argv[1], "--check-system"))
        return tool_check_system(argv[2], argc - 3, argv + 3);
    if (argc == 2 && !strcmp(argv[1], "--bcb-status"))
        return tool_bcb_arg(BCB_STATUS, NULL);
    if (argc == 3 && !strcmp(argv[1], "--bcb-activate"))
        return tool_bcb_arg(BCB_ACTIVATE, argv[2]);
    if (argc == 2 && !strcmp(argv[1], "--bcb-success"))
        return tool_bcb_arg(BCB_SUCCESS, NULL);
    if (argc == 2 && !strcmp(argv[1], "--bcb-unconfirm"))
        return tool_bcb_arg(BCB_UNCONFIRM, NULL);

    /* Never pass an unrecognized or malformed flag to reboot_into(). */
    if (argc > 1 && argv[1][0] == '-') {
        dprintf(2, "%s: unknown option or wrong argument count: %s (try --help)\n",
                argv[0], argv[1]);
        return 2;
    }

    const char *mode = (argc > 1) ? argv[1] : "recovery";

    dprintf(1, "rebooting into \"%s\"...\n", mode);
    reboot_into(mode);
    dprintf(2, "the kernel refused the boot mode \"%s\": %s\n",
            mode, strerror(errno));
    return 1;
}

int main(int argc, char **argv)
{
    if (getpid() != 1)
        return tool_main(argc, argv);

    mkdir("/dev", 0755);
    mkdir("/proc", 0755);
    mkdir("/sys", 0755);
    int dtr = mount("devtmpfs", "/dev", "devtmpfs", 0, NULL);
    mount("proc", "/proc", "proc", 0, NULL);
    mount("sysfs", "/sys", "sysfs", 0, NULL);
    /* debugfs, for the eMMC's own health.
     *
     * The flash reports wear through PRE_EOL_INFO and two life-time estimates
     * in the Extended CSD, and on this kernel the only way to read them is
     * /sys/kernel/debug/mmc0/mmc0:0001/ext_csd — the generic sysfs life_time
     * and pre_eol_info attributes are a Linux 4.9 addition and 3.18 has
     * neither. Samsung's vendor samsung_smart attribute exists here and
     * answers "version 0, error mode: Invalid", so it is not a route either.
     *
     * Without this the directory is empty and the health of the part we are
     * writing to is unreadable on the OS doing the writing. Confirmed on Test
     * Echo 2, 2026-09-06: mounting it by hand returned rc=0 and the dump read
     * straight out (PRE_EOL_INFO normal, 10-20% of rated life used).
     *
     * mkdir first: the kernel provides the mount point on a normal Android
     * boot and our ramdisk does not. */
    mkdir("/sys/kernel/debug", 0755);
    mount("debugfs", "/sys/kernel/debug", "debugfs", 0, NULL);
    mkdir("/dev/block", 0755);

    /* Every device node, from sysfs -- see mknodes(). Before anything else,
     * because the boot trail is written to a raw partition node. */
    int nodes = mknodes();
    mkdir("/dev/pts", 0755);
    mount("devpts", "/dev/pts", "devpts", 0, NULL);

    note("EM64-INIT-OK acm-console\n");
    note("stage=mounts done devtmpfs_rc=%d nodes=%d tty=%d\n", dtr, nodes,
         access(TTY, F_OK));
    led_claim();
    led_step();                                  /* 1: mounts and device nodes */

    /* /system read-only: this is a diagnostic boot and nothing here should be
     * able to damage the Android install we still rely on for recovery. */
    mkdir("/system", 0755);
    /* Which partition, from the stamp the packer put on our own cmdline --
     * see cmdline_system_part(). Read here rather than at the top of main so
     * the number appears in the stage line beside the mount it explains. */
    char cmdl[4096] = "";
    int cfd = open("/proc/cmdline", O_RDONLY);
    if (cfd >= 0) {
        ssize_t cn = read(cfd, cmdl, sizeof cmdl - 1);
        close(cfd);
        if (cn > 0)
            cmdl[cn] = 0;
    }
    int sysp = cmdline_system_part(cmdl);
    char sysdev[64];
    int r = -1;
    if (is_nand_board()) {
        /* Crumpet (SLC NAND): kernel cmdline carries
         * ubi.mtd=userdata,... ubi.block=1,<slot> and androidboot.slot_suffix=_a|_b.
         * system_a is ubiblock1_0, system_b is ubiblock1_1 (both SquashFS). */
        int vol = cmdline_slot(cmdl);
        if (vol < 0) {
            note("stage=mount_system unknown slot_suffix on NAND\n");
            sysp = -1;
        } else {
            snprintf(sysdev, sizeof sysdev, "/dev/block/ubiblock1_%d", vol);
            for (int tries = 0; tries < 100 && access(sysdev, F_OK) != 0; tries++) {
                char alt[64];
                snprintf(alt, sizeof alt, "/dev/ubiblock1_%d", vol);
                if (access(alt, F_OK) == 0) {
                    snprintf(sysdev, sizeof sysdev, "%s", alt);
                    break;
                }
                mknodes();
                usleep(50000);
            }
            r = mount(sysdev, "/system", "squashfs", MS_RDONLY, NULL);
            sysp = vol;
        }
    } else {
        snprintf(sysdev, sizeof sysdev, "/dev/block/mmcblk0p%d", sysp);
        r = mount(sysdev, "/system", "ext4", MS_RDONLY, NULL);
    }

    /* FireOS 6 is SYSTEM-AS-ROOT: the partition's root is the Android root
     * filesystem — init, init.rc, fstab.mt8163, sbin — with the real tree in a
     * nested `system/`, where FireOS 5 puts that tree at the partition root.
     * So every absolute /system/... path in this file is one directory short
     * on FireOS 6: the shell the console execs, the linker, wpa_supplicant,
     * wmt_loader and the WiFi firmware.
     *
     * The mount SUCCEEDS either way, which is what made this expensive to
     * find (measured on hardware 2026-09-12, FireOS 6.5.7.4 under amonet
     * v2.0.0): stage 2 passed, the console execs /system/bin/sh and exits 127
     * so the supervisor respawned it every few seconds, and the WiFi stage sat
     * at 11 for ever with no wlan0. Nothing said /system was unusable.
     *
     * Bind the nested tree over the mountpoint rather than resolving a prefix
     * per call site. A prefix cannot work here: `vendor` and `etc` inside a
     * system-as-root partition are ABSOLUTE symlinks to /system/..., which
     * point at themselves once the partition is mounted at /system — ELOOP,
     * measured. Binding makes them resolve exactly as they do on a real
     * FireOS 6 boot, and leaves every path below untouched, including the
     * vendor-versus-system WiFi tool resolution, which is already correct and
     * only ever needed the right root.
     *
     * Detected by what RUNS rather than by a build property: the shell is what
     * the console execs and what everything below depends on. */
    int nested = 0;
    if (!r && access("/system/bin/sh", X_OK) != 0
           && access("/system/system/bin/sh", X_OK) == 0) {
        nested = mount("/system/system", "/system", NULL, MS_BIND, NULL) == 0;
        if (!nested)
            note("stage=mount_system bind_errno=%d\n", errno);
    }
    note("stage=mount_system part=%d rc=%d errno=%d nested=%d sh=%d\n",
         sysp, r, r ? errno : 0,
         nested, access("/system/bin/sh", X_OK));

    /* A mount that landed on a tree with no shell is not a working /system,
     * and reading it as one is precisely what let that boot look healthy. */
    if (r || access("/system/bin/sh", X_OK) != 0) led_fail(); else led_step();  /* 2: /system */

    /* /data read-WRITE: the firmware keeps config, wake-word models and logs
     * there. /system stays read-only — nothing here should be able to damage
     * the Android install we still rely on for recovery. */
    mkdir("/data", 0755);

    /* Check /data before mounting it read-write.
     *
     * This is the one partition emOS writes, and the one whose loss a remote
     * user cannot recover from. e2fsck is on /system (which is already mounted
     * by this point, read-only, so it is safe to run from). -p is preen mode:
     * fix only what is unambiguously safe and never ask a question, because
     * there is nobody at the console to answer one. Anything needing a real
     * decision is left alone and shows up in the trail.
     *
     * OURS FIRST (/sbin/e2fsck, emos/tools/build-e2fsck.sh), then Amazon's.
     * The Dot 3's FireOS 6 has no ext4 checker at all, so before emOS carried
     * one every donut boot mounted /data unchecked behind a failed exec's
     * status. Now a missing checker is named in the trail.
     */
    if (is_nand_board()) {
        /* UBIFS is journaled and self-healing; e2fsck does not apply. */
        note("stage=fsck_data status=0 by=ubifs-skip\n");
        led_step();                              /* 3: fsck /data */
        for (int tries = 0; tries < 100 && access("/dev/ubi1_3", F_OK) != 0; tries++) {
            mknodes();
            usleep(50000);
        }
        r = mount("ubi1:userdata", "/data", "ubifs", 0, NULL);
        if (r != 0)
            r = mount("/dev/ubi1_3", "/data", "ubifs", 0, NULL);
    } else {
        static const char *const fscks[] = { "/sbin/e2fsck", "/system/bin/e2fsck",
                                             NULL };
        const char *fsck_bin = first_exec(fscks);
        int fs = -1;
        if (fsck_bin) {
            char *fsck[] = { (char *)fsck_bin, "-p", "/dev/block/mmcblk0p16", NULL };
            fs = run_wait(fsck);
        }
        note("stage=fsck_data status=%d by=%s\n", fs, fsck_bin ? fsck_bin : "none");
        led_step();                              /* 3: fsck /data */

        r = mount("/dev/block/mmcblk0p16", "/data", "ext4", 0, NULL);
    }
    if (r == 0)
        trail_open();
    note("stage=mount_data rc=%d errno=%d\n", r, r ? errno : 0);
    /* Which kernel booted, in the file only: it is ~200 bytes the raw 1024
     * cannot spare, and only matters once the boot gets this far. */
    int vfd = open("/proc/version", O_RDONLY);
    if (vfd >= 0) {
        char v[200];
        int vn = read(vfd, v, sizeof v - 1);
        close(vfd);
        if (vn > 0) {
            v[vn] = 0;
            v[strcspn(v, "\n")] = 0;
            note("kernel %s\n", v);
        }
    }
    if (r) led_fail(); else led_step();          /* 4: /data */

    /* Android's own root has these two symlinks and a surprising amount of
     * /system depends on them — the kernel firmware loader most of all, which
     * is what kept wlan0 from ever appearing. */
    /* /etc is a real directory of symlinks, NOT a symlink to /system/etc.
     *
     * Android's root symlinks it, and copying that costs the system a writable
     * /etc, because /system is mounted read-only and must stay that way. The
     * casualty is resolv.conf: FireOS keeps resolvers in properties and ships
     * no /system/etc/resolv.conf at all, so a symlinked /etc means the device
     * can never have working DNS. A symlink farm gives every /system/etc entry
     * at its expected path AND room to add our own files beside them.
     *
     * /vendor stays a plain symlink — nothing needs to write there.
     */
    mkdir("/etc", 0755);
    if (symlink("/system/vendor", "/vendor") != 0)
        note("stage=vendor symlink errno=%d\n", errno);
    /* Probed rather than assumed, for the reason the farm below is: the
     * kernel firmware loader reads through this link, so losing it presents
     * as wlan0 never appearing — a WiFi fault, three layers from a symlink.
     * /vendor/firmware is the thing that has to resolve, and it exists on
     * both bases (checked on FireOS 5 and 6, 2026-09-21), so it tests the
     * link, its target and the tree behind it in one call.
     *
     * It cannot fail today — / is the ramdisk and build.sh creates no
     * /vendor for EEXIST to collide with — which is exactly why it is worth
     * one line now rather than an evening later. */
    note("stage=vendor link=%d\n", access("/vendor/firmware", F_OK) == 0);
    DIR *ed = opendir("/system/etc");
    if (ed) {
        struct dirent *de;
        while ((de = readdir(ed))) {
            if (de->d_name[0] == '.')
                continue;
            char src[512], dst[512];
            snprintf(src, sizeof src, "/system/etc/%s", de->d_name);
            snprintf(dst, sizeof dst, "/etc/%s", de->d_name);
            /* EEXIST is the design: a name the ramdisk already has (build.sh
             * ships /etc/os-release) is kept, so it is not a failure. */
            if (symlink(src, dst) != 0 && errno != EEXIST)
                note("stage=etc link %s errno=%d\n", de->d_name, errno);
        }
        closedir(ed);
    }
    note("stage=etc farm=%d\n", access("/etc/dhcpcd", F_OK) == 0);
    led_step();                                  /* 5: /etc */

    /* Preserve the previous boot's kernel log.
     *
     * MediaTek's ram_console publishes it at /proc/last_kmsg across a warm
     * reset, and it is the ONLY channel this device has for a crash: there is
     * no pstore on this kernel, and a fault that takes the box down leaves
     * nothing in any userspace log. It was what root-caused a spontaneous
     * reboot to a kernel data abort in the audio IRQ handler — but only
     * because someone happened to read it within two minutes, since the NEXT
     * reboot overwrites it. Copying it here means every crash survives for
     * whoever asks about it later, including a user on the other side of the
     * world who has since rebooted twice.
     */
    /* RAM-backed scratch for logs and runtime state, so routine logging never
     * touches the eMMC. 4MB is ample for a 256KB x2 syslog rotation. */
    mkdir("/tmp", 01777);          /* rootfs is a ramdisk: RAM-backed, as on stock */
    mkdir("/run", 0755);
    mount("tmpfs", "/run", "tmpfs", 0, RUN_MOUNT_OPTS);

    mkdir("/data/emos", 0755);

    /* Name the device. The kernel default is "android", so every console
     * session and every log line said root@android — which is actively
     * misleading on a device whose whole point is that Android is gone, and
     * useless for telling two Echoes apart over USB.
     *
     * SETTING THE KERNEL HOSTNAME IS NOT ENOUGH, and this used to claim it
     * was: "mksh reads gethostname() when it builds its prompt". It does not.
     * Android's /system/etc/mkshrc builds $HOSTNAME itself, and its two
     * fallbacks are `getprop ro.product.device` — empty here, since emOS runs
     * no property service — and then the LITERAL string "android". So the
     * hostname was set correctly on every boot and every prompt still read
     * root@android. Measured on EFF 2026-09-21: `hostname` answered
     * em-G090LF7A8B9C0D1E while $HOSTNAME in the same shell was "android".
     *
     * The fix is to put HOSTNAME in the environment init hands its children,
     * which makes mkshrc's `: ${HOSTNAME:=...}` a no-op. Both envp arrays
     * carry it: spawn() for services — including the EchoMuse server, whose
     * children are the dashboard's console sessions — and start_console()
     * for the USB serial console.
     *
     * Falls back to plain "emos" when the serial cannot be read: a nameless
     * device is better than a boot that stopped over a cosmetic. */
    {
        char host[80];
        const char *sn = serialno();
        snprintf(host, sizeof host, *sn ? "em-%s" : "emos", sn);
        snprintf(host_env_serial, sizeof host_env_serial, "HOSTNAME=%s", host);
        /* Via /proc rather than sethostname(2): bionic does not declare that
         * at API 21, and an implicit declaration in a static PID 1 is not
         * something to ship — the failure would be silent and on the device.
         * The sysctl is equivalent and wr() is already the way everything
         * else here writes to /proc. */
        int hr = wr("/proc/sys/kernel/hostname", host);
        note("hostname=%s rc=%d\n", host, hr);
    }

    /* Rollback bookkeeping. This runs as early as /data allows, because a boot
     * that dies later must still have been counted — the counter is the only
     * evidence that the previous boots failed. */
    int tries = read_state();
    if (tries < 0)
        tries = 0;
    note("stage=boot try=%d\n", tries + 1);
    if (tries >= MAX_TRIES && access(GOODIMG, R_OK) == 0) {
        note("rollback: %d unconfirmed boots, restoring known-good\n", tries);
        restore_good(tries);            /* reboots; returns only on failure */
    }
    write_state(tries + 1);
    /* Is this image on trial? Armed only while a failed trial still has a
     * rollback to count toward: past MAX_TRIES with nothing to restore, a
     * device that stays up is worth more than one rebooting every three
     * minutes for ever. */
    int ts = trial_state();
    on_trial = ts == TRIAL_ACTIVE;
    trial_armed = on_trial && tries < MAX_TRIES;
    if (ts != TRIAL_NONE)
        note("trial: %s armed=%d\n",
             ts == TRIAL_ACTIVE ? "this image" : "stale mark removed",
             trial_armed);
    int lk = open("/proc/last_kmsg", O_RDONLY);
    if (lk >= 0) {
        /* Rotate, so a device that reboot-loops cannot overwrite the crash
         * that started it with the boring ones that followed. */
        rename("/data/emos/last_kmsg.1", "/data/emos/last_kmsg.2");
        rename("/data/emos/last_kmsg.prev", "/data/emos/last_kmsg.1");
        int out = open("/data/emos/last_kmsg.prev", O_WRONLY | O_CREAT | O_TRUNC, 0644);
        long long copied = 0;
        if (out >= 0) {
            char b[8192];
            int n;
            while ((n = read(lk, b, sizeof b)) > 0) {
                if (write(out, b, n) != n)
                    break;
                copied += n;
            }
            close(out);
        }
        close(lk);
        note("stage=last_kmsg bytes=%lld\n", copied);
    led_step();                                  /* 6: previous kernel log kept */
    }

    /* Put busybox's applets on PATH.
     *
     * /system ships busybox with 354 applets — vi, head, tail, sed, awk, less,
     * find, xargs, diff, stat, nc, wget, tar — but nothing symlinks them, so
     * every one has to be invoked as `busybox tail`, which is miserable over a
     * serial console and is most of what makes this device feel primitive.
     * Android's toolbox has none of them.
     *
     * Only applets that do NOT already exist in /system/bin or /system/xbin are
     * linked, so `busybox --install` is deliberately not used: /sbin comes
     * first on PATH, and installing all 354 would shadow toolbox's ps, mount,
     * id and kill with busybox versions that print different output. Nothing
     * the firmware execs (tinymix, stop, getprop, svc, pm) is a busybox applet,
     * and it stays that way by construction. 301 applets link on this build.
     *
     * A shell is used here, unlike everywhere else in this file, because by
     * this point /system is mounted and sh is the same binary we hand the
     * console. The no-shell rule exists for the early boot path, where a
     * broken interpreter is indistinguishable from a kernel that never ran.
     */
    mkdir("/sbin", 0755);
    /* By absolute path, since on FireOS 6 busybox is not in /system/bin and
     * so not on PATH yet — which is the whole reason these links exist. */
    const char *bb_app = busybox_path();
    if (!bb_app)
        bb_app = "/system/bin/busybox";
    char applets[512];
    snprintf(applets, sizeof applets,
        "for a in $(%s --list); do "
        "  [ -e /system/bin/$a ] || [ -e /system/xbin/$a ] || "
        "    %s ln -sf %s /sbin/$a; "
        "done", bb_app, bb_app, bb_app);
    char *link[] = { "/system/bin/sh", "-c", applets, NULL };
    int lst = 0;
    waitpid(spawn(link), &lst, 0);
    note("stage=applets status=%d vi=%d\n", lst, access("/sbin/vi", X_OK));
    led_step();                                  /* 7: busybox applets */

    /* Device mode: cmode 2 is charging-only, cmode 1 is device. */
    r = wr("/sys/devices/platform/mt_usb/cmode", "1");
    note("mt_usb cmode=1 rc=%d\n", r);

    usbwr("enable", "0");
    usbwr("idVendor", "1949");
    usbwr("idProduct", "2007");
    /* Say what this is. Without these the descriptor carries no strings at all
     * and the host falls back to whatever it has cached for the port — on a
     * Mac that showed as "MT65xx Android Phone", left over from the same
     * device in preloader or FireOS mode, so the operator picking a serial
     * port in the provisioning wizard has nothing to aim at. Stock sets all
     * three (Amazon / AEOBC / serial); we were setting none. */
    usbwr("iManufacturer", "EchoMuse");
    usbwr("iProduct", "emOS console");
    if (*serialno())
        usbwr("iSerial", serialno());
    usbwr("f_acm/instances", "1");
    usbwr("functions", "acm");
    usbwr("bDeviceClass", "02");
    usbwr("enable", "1");
    led_step();                                  /* 8: USB gadget */

    for (int i = 0; i < 15; i++) {
        sleep(1);
        if (access(TTY, F_OK))
            mknodes();                  /* registered with the gadget */
        char tag[32];
        snprintf(tag, sizeof tag, "wait=%d tty=%d", i, access(TTY, F_OK));
        rdstate(tag);
        if (access(TTY, F_OK) == 0) {
            led_step();                              /* 9: console */
            break;
        }
    }

    /* WiFi is a supervised service like everything else — see svc_add below.
     * It is NOT forked here.
     *
     * It was, once, and the leftover fork survived the move to the supervisor,
     * so two WiFi stages ran concurrently: two wmt_loaders, two 6620_launchers
     * and two `echo 1 > /dev/wmtWifi` power-ons racing each other on the
     * MediaTek combo chip. The device crash-boot-looped. That is the same
     * subsystem whose firmware assert took a kernel down on 2026-09-04, so
     * racing its power-on is not a small thing to get wrong.
     */

    /* Local logging. Both of these are LOCAL ONLY and must stay that way:
     * busybox syslogd forwards to a remote host with -R and listens with -R
     * plus -L, and emOS holds no inbound sockets at all. klogd feeds the
     * kernel ring into the same file so a userspace fault and the kernel
     * message that explains it land in one timestamped stream. */
    /* Routine logging goes to a RAM ring, NOT to flash.
     *
     * This device is meant to run for years on eMMC that cannot be replaced,
     * and a syslog writing continuously is pure wear for logs nobody reads:
     * measured at ~19 bytes/s idle, so ~1.6MB a day, forever. -C gives an
     * in-memory circular buffer instead, read with `logread`, costing zero
     * writes. (A console session inflates that rate a hundredfold, because
     * this kernel logs one line PER BYTE transmitted on ttyGS0 — so the
     * measurement above is the idle device, not a device being debugged.)
     *
     * A tmpfs is used rather than busybox's own -C ring, which needs System V
     * shared memory this kernel does not have — `logread` returns "can't find
     * syslogd buffer: Function not implemented". tmpfs is present and gives
     * the same property: the log lives in RAM and costs no writes.
     *
     * Flash is reserved for post-mortems, which is the thing actually worth
     * keeping: the previous boot's kernel log is copied at startup, and
     * dump_log() spills the ring on the way down. Crashes survive; chatter
     * does not.
     */
    const char *bb_log = busybox_path();
    char *bbl = (char *)(bb_log ? bb_log : "/system/bin/busybox");
    char *syslogd[] = { bbl, "syslogd", "-n",
                        "-O", "/run/messages", "-s", "256", "-b", "2", NULL };
    char *klogd[]   = { bbl, "klogd", "-n", NULL };

    /* EchoMuse itself, via its OWN supervisor rather than directly.
     *
     * start_server.sh owns the A/B slot symlink, the fast-exit backoff and the
     * log trimming that the OTA system depends on, so init starting the binary
     * would quietly bypass firmware rollback. Android's init launched the same
     * script; emOS does the job it used to. It is absent on a device where
     * EchoMuse has not been installed, which is an ordinary state, not a fault.
     */
    char *echomuse[] = { "/system/bin/sh", "/data/local/bin/start_server.sh",
                         NULL };

    svc_add("net", NULL, NULL, NULL);       /* forked in-process, see below */
    svc_add("syslogd", syslogd, NULL, NULL);
    svc_add("klogd", klogd, NULL, NULL);
    /* EchoMuse waits for the network stage to finish, and the wait is about
     * the LED RING as much as connectivity. The firmware claims the ring the
     * moment it starts, so a server starting mid-boot drives the same twelve
     * LEDs as the boot progress bar and the two fight — the identical
     * two-writer conflict, over the same i2C device, that the kernel's
     * boot_animation caused. Waiting for /run/net-up means the ring has
     * finished and faded before the firmware touches it, and EchoMuse has a
     * controller to reach when it does start. */
    svc_add("echomuse", echomuse, "/data/local/bin/start_server.sh",
            "/run/net-up");
    /* `req` is given even though start_console() supplies its own argv: the
     * supervisor's absent-check reads req, falling back to argv[0], and this
     * service has neither. Without it an unexecutable shell is respawned every
     * few seconds for ever, which on the USB console looks like the banner
     * cycling rather than like a failure -- and that is exactly how the FireOS
     * 6 system-as-root layout hid for a day, with /system mounted, stage 2
     * passed and the ring throbbing happily. Every other service would have
     * said `svc <name> absent` once and stopped. */
    svc_add("console", NULL, "/system/bin/sh", NULL);  /* tty is its stdio */
    /* SSH, forked in-process like net. Independent of EchoMuse on purpose:
     * it is the way in when the server will not start. Absent on an image
     * with no tinysshd, said once. Off until the owner turns it on. */
    svc_add("ssh", NULL, SSH_BIN, FW_MARK);

    supervise();
    return 0;
}

/* ── Supervision ─────────────────────────────────────────────────────────────
 *
 * PID 1 has three jobs and the first version of this init did only one of
 * them: it supervised a console, never reaped orphans (so anything that
 * reparented to init became a permanent zombie), and had no shutdown path at
 * all — reboots went through `reboot -f`, which leaves /data mounted
 * read-write with unflushed writes. ext4's journal covered for that, but a
 * corrupted /data is precisely the failure a remote user cannot recover from.
 */

#define MAX_SVC 8
struct svc {
    const char  *name;
    char *const *argv;   /* NULL for the two services started specially */
    const char  *req;    /* must exist for the service to run; NULL = argv[0] */
    const char  *after;  /* wait until this exists; unlike req, keep waiting */
    pid_t        pid;
    time_t       started;
    int          fails;  /* consecutive fast exits */
    int          gone;   /* logged as not-installed; stop trying */
};
static struct svc svcs[MAX_SVC];
static int nsvc;

static volatile sig_atomic_t want_shutdown;

static void on_term(int sig) { (void)sig; want_shutdown = 1; }

static void svc_add(const char *name, char *const *argv, const char *req,
                    const char *after)
{
    if (nsvc < MAX_SVC)
        svcs[nsvc++] = (struct svc){ .name = name, .argv = argv, .req = req,
                                     .after = after, .pid = -1 };
}

/* How long to wait before restarting a service that keeps dying.
 *
 * A service that exits immediately used to be restarted every 2s forever,
 * which spins PID 1, fills the log with its own failure, and buries whatever
 * else was wrong. Anything that survives FAST_EXIT is treated as a normal
 * run and resets the count; repeated fast exits back off 2,4,8,16,32,60s and
 * stay at a minute. It never gives up permanently, because the reason is
 * usually transient on this hardware — a PCM still held, a partition not
 * mounted yet — and a device that has quietly stopped trying is worse than
 * one that is still retrying slowly.
 */
#define FAST_EXIT 10
static int svc_backoff(int fails)
{
    if (fails <= 1)
        return 2;
    int b = 2 << (fails - 1);
    return b > 60 ? 60 : b;
}

/* The console is the one service that needs a controlling terminal, and it
 * cannot be started until the host has attached to the ACM gadget. A console
 * that exits once because nobody was listening yet is indistinguishable from
 * one that never worked, which is why it is respawned rather than run once. */
/* ── The console password ────────────────────────────────────────────────────
 *
 * The USB console hands out a root shell to anyone who plugs in a cable, and
 * the WiFi PSK is sitting in /data/misc/wifi/wpa_supplicant.conf. This puts a
 * prompt in front of the shell.
 *
 * It is a NOD TO SECURITY, not Fort Knox, and it should not be "hardened"
 * later into something more complicated: the record lives on /data, so anyone
 * who can hold the device deletes it from TWRP and walks in. It is an
 * inconvenience for a casual opportunist, nothing more.
 *
 * So why hash rather than compare a string? Because the two are not the same
 * asset. The hash does not protect the DEVICE — deleting the file defeats it
 * either way — it protects the PASSWORD, which the owner has probably reused
 * somewhere that matters. Someone who dumps /data should get work to do rather
 * than a credential.
 *
 * SHA-256 is written out by hand here because this is a static binary with no
 * crypto library available. bcrypt would be better in the abstract and is not
 * on the table; the iteration count is what buys margin instead, and it is
 * carried in the record so it can be raised without stranding devices holding
 * an older one. The controller's default of 100,000 rounds was measured on
 * this hardware at 0.32s — a login prompt, so nobody notices.
 *
 * The record is `<iterations>:<salt hex>:<hash hex>`, written by the firmware
 * from the controller's config push (config.WriteConsolePassword), and the
 * hash is sha256(salt||password) folded `iterations` times.
 * controller/em_console_pw.py is the other half of this and the two MUST
 * agree — tests/test_console_pw.py carries the shared vectors.
 *
 * A record we cannot read means NO password. That is deliberate: refusing
 * every login on the strength of a corrupt string would lock the owner out
 * with nothing to type, and the file is the only thing standing between them
 * and a device they own.
 */
#define CONSOLE_PW "/data/local/etc/echomuse/console.pw"

struct sha256 {
    unsigned int  h[8];
    unsigned char buf[64];
    unsigned long long len;
    int n;
};

static const unsigned int SHA_K[64] = {
    0x428a2f98,0x71374491,0xb5c0fbcf,0xe9b5dba5,0x3956c25b,0x59f111f1,
    0x923f82a4,0xab1c5ed5,0xd807aa98,0x12835b01,0x243185be,0x550c7dc3,
    0x72be5d74,0x80deb1fe,0x9bdc06a7,0xc19bf174,0xe49b69c1,0xefbe4786,
    0x0fc19dc6,0x240ca1cc,0x2de92c6f,0x4a7484aa,0x5cb0a9dc,0x76f988da,
    0x983e5152,0xa831c66d,0xb00327c8,0xbf597fc7,0xc6e00bf3,0xd5a79147,
    0x06ca6351,0x14292967,0x27b70a85,0x2e1b2138,0x4d2c6dfc,0x53380d13,
    0x650a7354,0x766a0abb,0x81c2c92e,0x92722c85,0xa2bfe8a1,0xa81a664b,
    0xc24b8b70,0xc76c51a3,0xd192e819,0xd6990624,0xf40e3585,0x106aa070,
    0x19a4c116,0x1e376c08,0x2748774c,0x34b0bcb5,0x391c0cb3,0x4ed8aa4a,
    0x5b9cca4f,0x682e6ff3,0x748f82ee,0x78a5636f,0x84c87814,0x8cc70208,
    0x90befffa,0xa4506ceb,0xbef9a3f7,0xc67178f2,
};

#define ROR(x, n) (((x) >> (n)) | ((x) << (32 - (n))))

static void sha256_block(struct sha256 *c, const unsigned char *p)
{
    unsigned int w[64], a, b, cc, d, e, f, g, h, t1, t2;
    for (int i = 0; i < 16; i++)
        w[i] = (unsigned int)p[i*4] << 24 | (unsigned int)p[i*4+1] << 16 |
               (unsigned int)p[i*4+2] << 8 | (unsigned int)p[i*4+3];
    for (int i = 16; i < 64; i++) {
        unsigned int s0 = ROR(w[i-15],7) ^ ROR(w[i-15],18) ^ (w[i-15] >> 3);
        unsigned int s1 = ROR(w[i-2],17) ^ ROR(w[i-2],19) ^ (w[i-2] >> 10);
        w[i] = w[i-16] + s0 + w[i-7] + s1;
    }
    a=c->h[0]; b=c->h[1]; cc=c->h[2]; d=c->h[3];
    e=c->h[4]; f=c->h[5]; g=c->h[6]; h=c->h[7];
    for (int i = 0; i < 64; i++) {
        unsigned int S1 = ROR(e,6) ^ ROR(e,11) ^ ROR(e,25);
        unsigned int ch = (e & f) ^ ((~e) & g);
        t1 = h + S1 + ch + SHA_K[i] + w[i];
        unsigned int S0 = ROR(a,2) ^ ROR(a,13) ^ ROR(a,22);
        unsigned int mj = (a & b) ^ (a & cc) ^ (b & cc);
        t2 = S0 + mj;
        h=g; g=f; f=e; e=d+t1; d=cc; cc=b; b=a; a=t1+t2;
    }
    c->h[0]+=a; c->h[1]+=b; c->h[2]+=cc; c->h[3]+=d;
    c->h[4]+=e; c->h[5]+=f; c->h[6]+=g; c->h[7]+=h;
}

static void sha256_init(struct sha256 *c)
{
    static const unsigned int iv[8] = {
        0x6a09e667,0xbb67ae85,0x3c6ef372,0xa54ff53a,
        0x510e527f,0x9b05688c,0x1f83d9ab,0x5be0cd19,
    };
    for (int i = 0; i < 8; i++)
        c->h[i] = iv[i];
    c->len = 0;
    c->n = 0;
}

static void sha256_update(struct sha256 *c, const void *data, unsigned len)
{
    const unsigned char *p = data;
    c->len += (unsigned long long)len * 8;
    while (len) {
        unsigned take = 64 - c->n;
        if (take > len)
            take = len;
        memcpy(c->buf + c->n, p, take);
        c->n += take; p += take; len -= take;
        if (c->n == 64) { sha256_block(c, c->buf); c->n = 0; }
    }
}

static void sha256_final(struct sha256 *c, unsigned char out[32])
{
    unsigned long long bits = c->len;
    unsigned char pad = 0x80;
    sha256_update(c, &pad, 1);
    pad = 0;
    while (c->n != 56)
        sha256_update(c, &pad, 1);
    unsigned char len8[8];
    for (int i = 0; i < 8; i++)
        len8[i] = (unsigned char)(bits >> (56 - i * 8));
    sha256_update(c, len8, 8);
    for (int i = 0; i < 8; i++) {
        out[i*4]   = (unsigned char)(c->h[i] >> 24);
        out[i*4+1] = (unsigned char)(c->h[i] >> 16);
        out[i*4+2] = (unsigned char)(c->h[i] >> 8);
        out[i*4+3] = (unsigned char)c->h[i];
    }
}

static int unhex(const char *s, unsigned char *out, int max)
{
    int n = 0;
    for (; s[0] && s[1] && n < max; s += 2, n++) {
        int hi = -1, lo = -1;
        for (int k = 0; k < 2; k++) {
            char ch = s[k];
            int v = ch >= '0' && ch <= '9' ? ch - '0'
                  : ch >= 'a' && ch <= 'f' ? ch - 'a' + 10
                  : ch >= 'A' && ch <= 'F' ? ch - 'A' + 10 : -1;
            if (v < 0)
                return -1;
            if (k == 0) hi = v; else lo = v;
        }
        out[n] = (unsigned char)(hi << 4 | lo);
    }
    return s[0] ? -1 : n;
}

/* Fold sha256(salt||password) `iters` times, matching em_console_pw.py. */
static void pw_hash(const unsigned char *salt, int saltlen,
                    const char *pw, long iters, unsigned char out[32])
{
    struct sha256 c;
    sha256_init(&c);
    sha256_update(&c, salt, saltlen);
    sha256_update(&c, pw, (unsigned)strlen(pw));
    sha256_final(&c, out);
    for (long i = 1; i < iters; i++) {
        unsigned char t[32];
        memcpy(t, out, 32);
        sha256_init(&c);
        sha256_update(&c, t, 32);
        sha256_final(&c, out);
    }
}

/* Read the record. Returns 0 when there is no password to enforce. */
static int pw_load(long *iters, unsigned char *salt, int *saltlen,
                   unsigned char want[32])
{
    int fd = open(CONSOLE_PW, O_RDONLY);
    if (fd < 0)
        return 0;
    char b[256];
    int n = read(fd, b, sizeof b - 1);
    close(fd);
    if (n <= 0)
        return 0;
    b[n] = 0;
    char *nl = strchr(b, '\n');
    if (nl) *nl = 0;

    char *c1 = strchr(b, ':');
    if (!c1) return 0;
    *c1++ = 0;
    char *c2 = strchr(c1, ':');
    if (!c2) return 0;
    *c2++ = 0;

    *iters = atol(b);
    if (*iters < 1)
        return 0;
    *saltlen = unhex(c1, salt, 32);
    if (*saltlen <= 0)
        return 0;
    return unhex(c2, want, 32) == 32;
}

/* Prompt on the console until the password is right.
 *
 * Runs in the console child, after the tty is its stdio and before the shell
 * is exec'd — so the boot trail and everything else the device prints stay
 * freely readable, and only the SHELL is behind the prompt.
 *
 * ECHO is turned off while typing, which on this console is doubly worth
 * doing: it stops the password appearing on the wire, and the device echoing
 * its own output back into its input is the trap that cost an evening here
 * once already (see README).
 */
/* Where the firmware writes the console idle timeout, in MINUTES. Beside the
 * password record and for the same reason: the firmware writes it and init
 * reads it, because the console has to work when EchoMuse is not running. */
/* Overridable like LEDDIR, so the off-target check can point it at a path it
 * is allowed to write. The CI runner is not root and /data does not exist
 * there, which the first version of tmoutcheck.c discovered the hard way. */
#ifndef CONSOLE_TMOUT
#define CONSOLE_TMOUT "/data/local/etc/echomuse/console.timeout"
#endif

/* Console idle timeout in SECONDS for the shell's TMOUT, or 0 for none.
 *
 * Stored in minutes because that is the unit it is chosen in (0, then 1-90);
 * multiplied here, at the one point of use, so the stored value and the
 * number on screen never disagree by a factor of sixty.
 *
 * Anything unparseable, negative or over the ceiling reads as NO timeout. Same
 * rule as the password record: refusing to behave on a corrupt string would
 * strand the owner, and the failure has to fall toward the console still
 * working. A too-SHORT timeout from a truncated read is the dangerous
 * direction — it presents as the device dropping the link — so a partial
 * number is rejected rather than used.
 */
static long console_timeout_secs(void)
{
    int fd = open(CONSOLE_TMOUT, O_RDONLY);
    if (fd < 0)
        return 0;
    char b[32];
    int n = (int)read(fd, b, sizeof b - 1);
    close(fd);
    if (n <= 0)
        return 0;
    b[n] = 0;

    long v = 0;
    int digits = 0;
    for (int i = 0; i < n; i++) {
        if (b[i] >= '0' && b[i] <= '9') {
            v = v * 10 + (b[i] - '0');
            digits++;
            if (v > 90)          /* over the ceiling; stop before overflowing */
                return 0;
        } else if (b[i] == '\n' || b[i] == '\r' || b[i] == ' ' || b[i] == '\t') {
            break;               /* trailing whitespace ends the number */
        } else {
            return 0;            /* anything else means the record is not a number */
        }
    }
    if (!digits || v <= 0)
        return 0;
    return v * 60;
}

static void console_gate(void)
{
    long iters;
    unsigned char salt[32], want[32], got[32];
    int saltlen;

    if (!pw_load(&iters, salt, &saltlen, want))
        return;

    struct termios t, saved;
    int have_t = tcgetattr(0, &t) == 0;
    if (have_t) {
        saved = t;
        t.c_lflag &= ~(unsigned)ECHO;
        tcsetattr(0, TCSANOW, &t);
    }

    for (int tries = 0; ; tries++) {
        /* Slow down after a few wrong answers. Not a lockout: there is no
         * lockout that a power cycle would not clear, and one that outlived a
         * reboot would lock out the owner rather than anyone else. */
        if (tries >= 3)
            sleep(tries > 8 ? 5 : 2);

        /* Console writes are best effort: a closed port ends the read
         * below, and there is no other place to report it. */
        const char *p = "\r\nemOS console password: ";
        (void)!write(1, p, strlen(p));

        char in[128];
        int n = 0;
        while (n < (int)sizeof in - 1) {
            char ch;
            int r = read(0, &ch, 1);
            if (r <= 0) {          /* cable pulled, or the port closed */
                if (have_t) tcsetattr(0, TCSANOW, &saved);
                _exit(0);
            }
            if (ch == '\r' || ch == '\n')
                break;
            if ((ch == 8 || ch == 127)) {      /* backspace */
                if (n) n--;
                continue;
            }
            in[n++] = ch;
        }
        in[n] = 0;
        (void)!write(1, "\r\n", 2);

        pw_hash(salt, saltlen, in, iters, got);
        int ok = 1;
        for (int i = 0; i < 32; i++)
            if (got[i] != want[i])
                ok = 0;
        memset(in, 0, sizeof in);
        if (ok)
            break;

        const char *no = "wrong\r\n";
        (void)!write(1, no, strlen(no));
    }

    if (have_t)
        tcsetattr(0, TCSANOW, &saved);
}

/* The console banner.
 *
 * Somebody reaching this console is usually doing so because something is
 * wrong, over a USB cable, with no dashboard. The four facts below are the
 * ones they would otherwise spend their first five minutes gathering, and
 * three of them are questions this session has actually had to ask by hand.
 *
 * The controller address is read from /proc/net/tcp rather than from any
 * stored value, because there isn't one — the firmware keeps its last-known
 * server in memory only. An ESTABLISHED connection to 8767 or 8770 IS the
 * controller, and reading it live means the banner says who we are talking to
 * now rather than who we once did.
 *
 * ASCII only and inside 80 columns: this is a vt100 over a serial gadget.
 */
static void tcp_peer(char *out, size_t n)
{
    out[0] = 0;
    FILE *f = fopen("/proc/net/tcp", "r");
    if (!f)
        return;
    char line[512];
    if (!fgets(line, sizeof line, f)) {          /* header */
        fclose(f);
        return;
    }
    while (fgets(line, sizeof line, f)) {
        unsigned int ra, rp, st;
        /* sl  local_address rem_address st ... */
        if (sscanf(line, "%*d: %*8x:%*4x %8x:%4x %2x", &ra, &rp, &st) != 3)
            continue;
        if (st != 0x01)                          /* ESTABLISHED */
            continue;
        if (rp != 8767 && rp != 8770)
            continue;
        snprintf(out, n, "%u.%u.%u.%u:%u",
                 ra & 0xff, (ra >> 8) & 0xff, (ra >> 16) & 0xff,
                 (ra >> 24) & 0xff, rp);
        break;
    }
    fclose(f);
}

static void iface_addr(char *out, size_t n)
{
    out[0] = 0;
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    if (s < 0)
        return;
    struct ifreq r;
    memset(&r, 0, sizeof r);
    strncpy(r.ifr_name, "wlan0", IFNAMSIZ - 1);
    if (ioctl(s, SIOCGIFADDR, &r) == 0) {
        struct sockaddr_in *a = (struct sockaddr_in *)&r.ifr_addr;
        unsigned char *b = (unsigned char *)&a->sin_addr;
        snprintf(out, n, "%u.%u.%u.%u", b[0], b[1], b[2], b[3]);
    }
    close(s);
}

static void console_banner(void)
{
    char host[80], ip[32], ctl[48];
    const char *sn = serialno();

    if (gethostname(host, sizeof host) != 0 || !host[0])
        snprintf(host, sizeof host, "emos");
    host[sizeof host - 1] = 0;
    iface_addr(ip, sizeof ip);
    tcp_peer(ctl, sizeof ctl);

    long up = mono_ms() / 1000;

    /* The version comes from /etc/os-release, which build.sh stamps from
     * `git describe --match 'emos-v*'`. Read rather than compiled in, so the
     * banner cannot disagree with the file everything else reads. */
    char ver[64] = "";
    FILE *osr = fopen("/etc/os-release", "r");
    if (osr) {
        char l[160];
        while (fgets(l, sizeof l, osr)) {
            if (strncmp(l, "VERSION=\"", 9) == 0) {
                char *q = strchr(l + 9, '"');
                if (q) {
                    *q = 0;
                    snprintf(ver, sizeof ver, "emOS %.58s", l + 9); /* 64 less "emOS " and NUL */
                }
                break;
            }
        }
        fclose(osr);
    }

    dprintf(1,
        "\r\n"
        "   ___  _ __ ___     ___  ___\r\n"
        "  / _ \\| '_ ` _ \\   / _ \\/ __|   EchoMuse\r\n"
        " |  __/| | | | | | | (_) \\__ \\   %s\r\n"
        "  \\___||_| |_| |_|  \\___/|___/   an Echo with no Amazon on it\r\n"
        "\r\n"
        "   host        %s\r\n"
        "   serial      %s\r\n"
        "   address     %s\r\n"
        "   controller  %s\r\n"
        "   up          %ldm %02lds\r\n"
        "\r\n"
        "   logs: /run/net.log  /run/messages  /tmp/server.log\r\n"
        "   /init recovery   reboot into TWRP  (Amazon's reboot cannot)\r\n"
        "\r\n",
        *ver ? ver : "emOS",
        host,
        *sn  ? sn  : "(unknown)",
        *ip  ? ip  : "no address",
        *ctl ? ctl : "not connected",
        up / 60, up % 60);
}

static pid_t start_console(void)
{
    int t = open(TTY, O_RDWR | O_NOCTTY);
    if (t < 0)
        return -1;
    pid_t pid = fork();
    if (pid == 0) {
        setsid();
        ioctl(t, TIOCSCTTY, 1);
        dup2(t, 0); dup2(t, 1); dup2(t, 2);
        if (t > 2) close(t);
        console_gate();
        console_banner();
        char *argv[] = { "/system/bin/sh", NULL };
        /* TMOUT is mksh's own idle timeout and costs no code here: an
         * interactive shell idle at its PROMPT for that long exits, init
         * respawns the console, and console_gate() above runs again. Timeout
         * and password gate are the same mechanism seen twice.
         *
         * Idle at the prompt, not wall clock — a long foreground command is
         * not killed under someone watching it, which matters because
         * `logread -f` on a device being debugged is exactly the session that
         * must not be dropped.
         *
         * The slot is left out of the array entirely when there is no
         * timeout, rather than set to 0: mksh treats TMOUT=0 as no timeout
         * too, but an absent variable cannot be misread by anything else
         * inheriting this environment. */
        /* Sized for the widest long, not for the 90-minute ceiling: the
         * bound is enforced by console_timeout_secs and a buffer that
         * depends on a check in another function is one refactor from
         * truncating. */
        char tmout[32];
        /* ANDROID_DATA is set because bionic looks for tzdata under it before
         * falling back to ANDROID_ROOT, and without it EVERY command run on
         * this console prints two lines of
         * `__bionic_open_tzdata_path: ANDROID_DATA not set!` before its own
         * output. Harmless, and it made the one channel available on a broken
         * device unreadable. */
        char *envp[] = { "HOME=/", "TERM=vt100", "ANDROID_ROOT=/system",
                         "ANDROID_DATA=/data",
                         "PATH=/sbin:/system/bin:/system/xbin", host_env_serial,
                         NULL, NULL };
        long tsec = console_timeout_secs();
        if (tsec > 0) {
            snprintf(tmout, sizeof tmout, "TMOUT=%ld", tsec);
            /* The FIRST NULL, which moved when host_env_serial was added above. A
             * fixed index here silently drops whichever entry it lands on —
             * the timeout or the hostname — and both fail quietly. */
            envp[6] = tmout;
        }
        execve("/system/bin/sh", argv, envp);
        _exit(127);
    }
    close(t);
    return pid;
}

/* Stop everything, flush, and let the kernel reset.
 *
 * Order matters and none of it is optional: SIGTERM first so daemons can
 * close their files, a bounded wait rather than an unbounded one (a service
 * that will not die must not hang the reboot forever), then sync twice and
 * remount /data read-only. The remount is the step that actually protects the
 * filesystem — sync alone leaves the journal open.
 */
static void do_shutdown(void)
{
    note("stage=shutdown\n");
    for (int i = 0; i < nsvc; i++)
        if (svcs[i].pid > 0)
            kill(svcs[i].pid, SIGTERM);
    for (int i = 0; i < 50; i++) {          /* up to 5s */
        if (waitpid(-1, NULL, WNOHANG) <= 0 && errno == ECHILD)
            break;
        usleep(100000);
    }
    kill(-1, SIGKILL);
    /* Spill the in-memory log to flash. One bounded write per shutdown is a
     * cost worth paying; the continuous stream that produced it is not. */
    char *dump[] = { "/system/bin/sh", "-c",
                     "cat /run/messages* > /data/emos/messages.last "
                     "2>/dev/null", NULL };
    run_wait(dump);
    sync();
    sync();
    note("stage=shutdown done\n");
    if (trail_fd >= 0) {
        close(trail_fd);
        trail_fd = -1;
    }
    mount(NULL, "/data", NULL, MS_REMOUNT | MS_RDONLY, NULL);
    sync();
    reboot(RB_AUTOBOOT);
}

/* ── SSH (tinysshd), per-Echo opt-in ─────────────────────────────────────────
 *
 * Off unless the owner turns it on for this Echo. The firmware writes the flag
 * and the keys from the controller's config push (config.WriteSSH); everything
 * else is here, in init, so SSH stays reachable when the EchoMuse server is
 * not running -- an out-of-band way in, which is the point of having it (Wil,
 * 2026-11-11). The firmware only REPORTS what is listening.
 *
 * init does the accept, because busybox is built with no listening daemons
 * (build-busybox.sh refuses tcpsvd) and tinysshd serves one connection on
 * stdin/stdout. Port 22 is opened in the filter only while listening, so an
 * Echo with SSH off stays outbound-only (see firewall()).
 *
 * Re-read every SSH_POLL_S: removing the flag, or the last key, closes the
 * port, ends live sessions and clears the copied keys within one tick.
 *
 * Keys are COPIED to a home on the ramdisk because tinysshd refuses an
 * authorized_keys whose directories are group-writable or not owned by the
 * user or root, and /data (system 0771) and /data/local (shell 0751) are
 * both. The host key stays on /data so its fingerprint survives a reboot.
 */
/* SSH_DIR and the rest are defined at the top, beside SYSDEV. */

/* Whether the owner wants SSH: the flag exists and at least one Ed25519 key
 * line is on record. A flag with no usable key is off -- a listener nobody can
 * log into is attack surface with no use. */
static int ssh_wanted(void)
{
    if (access(SSH_DIR "/enabled", F_OK) != 0)
        return 0;
    FILE *f = fopen(SSH_DIR "/authorized_keys", "r");
    if (!f)
        return 0;
    char line[2048];
    int ok = 0;
    while (!ok && fgets(line, sizeof line, f))
        ok = strncmp(line, "ssh-ed25519 ", 12) == 0;
    fclose(f);
    return ok;
}

/* Write `body` to `path` via a temp file and rename, so tinysshd never reads
 * a half-written file. Skips the write when the content is already there. */
static int ssh_put(const char *path, const char *body, size_t n, mode_t mode)
{
    char cur[8192];
    int fd = open(path, O_RDONLY);
    if (fd >= 0) {
        ssize_t r = read(fd, cur, sizeof cur);
        close(fd);
        if (r == (ssize_t)n && memcmp(cur, body, n) == 0)
            return 0;
    }
    char tmp[256];
    snprintf(tmp, sizeof tmp, "%s.tmp", path);
    fd = open(tmp, O_WRONLY | O_CREAT | O_TRUNC, mode);
    if (fd < 0)
        return -1;
    int bad = write(fd, body, n) != (ssize_t)n;
    fchmod(fd, mode);
    close(fd);
    if (bad || rename(tmp, path) != 0) {
        unlink(tmp);
        return -1;
    }
    return 1;
}

/* Copy only the ssh-ed25519 lines, the one key type tinysshd accepts, so
 * nothing else on record is passed to it. Returns how many were copied. */
static int ssh_copy_keys(void)
{
    char out[8192];
    size_t n = 0;
    int keys = 0;
    FILE *f = fopen(SSH_DIR "/authorized_keys", "r");
    if (f) {
        char line[2048];
        while (fgets(line, sizeof line, f)) {
            size_t l = strlen(line);
            if (strncmp(line, "ssh-ed25519 ", 12) != 0 || line[l - 1] != '\n'
                || n + l >= sizeof out)
                continue;
            memcpy(out + n, line, l);
            n += l;
            keys++;
        }
        fclose(f);
    }
    mkdir(SSH_HOME, 0755);
    chmod(SSH_HOME, 0755);
    mkdir(SSH_HOME "/.ssh", 0700);
    chmod(SSH_HOME "/.ssh", 0700);
    if (ssh_put(SSH_HOME "/.ssh/authorized_keys", out, n, 0600) < 0)
        return -1;
    return keys;
}

/* tinysshd refuses authorized_keys when any directory from the home up to /
 * is group- or world-writable, sticky or not: with /run a bare 1777 tmpfs it
 * refused every key (15LE, 2026-11-23). Returns the first such directory, or
 * NULL when the whole path is safe. */
static const char *ssh_unsafe_dir(void)
{
    static char p[256];
    snprintf(p, sizeof p, "%s", SSH_HOME);
    for (;;) {
        struct stat st;
        if (stat(p, &st) != 0 || (st.st_mode & 022))
            return p;
        if (!strcmp(p, SSH_SAFE_TOP) || !strcmp(p, "/"))
            return NULL;
        char *sl = strrchr(p, '/');
        if (sl == p)
            p[1] = 0;
        else
            *sl = 0;
    }
}

/* tinysshd builds the session's environment from scratch, so without this
 * every /system binary that reads the clock prints bionic's two
 * `__bionic_open_tzdata_path: ... not set!` lines and falls back to UTC
 * (15LE, 2026-11-23). Same two variables as the console's envp. */
static int ssh_login(void)
{
    static const char sh[] =
        "#!" SSH_SH "\n"
        "ANDROID_ROOT=/system ANDROID_DATA=/data\n"
        "export ANDROID_ROOT ANDROID_DATA\n"
        "exec " SSH_SH " \"$@\"\n";
    return ssh_put(SSH_LOGIN, sh, sizeof sh - 1, 0755) < 0 ? -1 : 0;
}

/* tinysshd finds root's home and shell with getpwnam(), and Android ships no
 * /etc/passwd; /etc is the ramdisk's own directory (a symlink farm), so this
 * file never reaches /system. */
static int ssh_passwd(void)
{
    static const char pw[] = "root:x:0:0:root:" SSH_HOME ":" SSH_LOGIN "\n";
    struct stat st;
    if (lstat(SSH_PASSWD, &st) == 0 && S_ISLNK(st.st_mode))
        unlink(SSH_PASSWD);
    return ssh_put(SSH_PASSWD, pw, sizeof pw - 1, 0644) < 0 ? -1 : 0;
}

/* The host key, made once and kept on /data. tinysshd is a multi-call binary
 * that picks the program from argv[0]. */
static int ssh_hostkey(void)
{
    if (access(SSH_DIR "/hostkeys/ed25519.pk", F_OK) == 0)
        return 0;
    char *mk[] = { "tinysshd-makekey", SSH_DIR "/hostkeys", NULL };
    pid_t p = fork();
    if (p == 0) {
        execv(SSH_BIN, mk);
        _exit(127);
    }
    int st = 0;
    if (p < 0 || waitpid(p, &st, 0) != p || !WIFEXITED(st)
        || WEXITSTATUS(st) != 0)
        return -1;
    return access(SSH_DIR "/hostkeys/ed25519.pk", F_OK) == 0 ? 0 : -1;
}

/* Admit or stop admitting inbound TCP to SSH_PORT. -D is repeated so a rule
 * added twice (a restart mid-open) is removed whole. */
static void ssh_firewall(int open_it)
{
    char cmd[256];
    if (open_it)
        snprintf(cmd, sizeof cmd,
                 "for T in iptables ip6tables; do $T -C INPUT -p tcp --dport %d"
                 " -j ACCEPT 2>/dev/null || $T -I INPUT -p tcp --dport %d"
                 " -j ACCEPT 2>/dev/null; done; true", SSH_PORT, SSH_PORT);
    else
        snprintf(cmd, sizeof cmd,
                 "for T in iptables ip6tables; do i=0; while [ $i -lt 8 ] &&"
                 " $T -D INPUT -p tcp --dport %d -j ACCEPT 2>/dev/null; do"
                 " i=$((i+1)); done; done; true", SSH_PORT);
    char *argv[] = { SSH_SH, "-c", cmd, NULL };
    run_wait(argv);
}

static int ssh_listen(void)
{
    int s = socket(AF_INET, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (s < 0)
        return -1;
    int one = 1;
    setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &one, sizeof one);
    struct sockaddr_in a = { .sin_family = AF_INET,
                             .sin_port = htons(SSH_PORT),
                             .sin_addr.s_addr = htonl(INADDR_ANY) };
    if (bind(s, (struct sockaddr *)&a, sizeof a) != 0 || listen(s, 4) != 0) {
        close(s);
        return -1;
    }
    return s;
}

/* One connection: tinysshd on the socket, in its own session so turning SSH
 * off can end it and everything under it. stderr is tinysshd's log. */
static pid_t ssh_serve(int c)
{
    pid_t p = fork();
    if (p != 0)
        return p;
    setsid();
    dup2(c, 0);
    dup2(c, 1);
    int n = netlog_open();
    if (n < 0)
        n = open("/dev/null", O_RDWR);
    if (n >= 0)
        dup2(n, 2);
    for (int fd = 3; fd < 64; fd++)
        close(fd);
    char *argv[] = { "tinysshd", SSH_DIR "/hostkeys", NULL };
    char *envp[] = { "PATH=/sbin:/system/bin:/system/xbin",
                     "ANDROID_ROOT=/system", "ANDROID_DATA=/data", NULL };
    execve(SSH_BIN, argv, envp);
    _exit(127);
}

/* FW_MARK's inode: net_main replaces it after every firewall() flush. */
static ino_t ssh_fw_ino(void)
{
    struct stat st;
    return stat(FW_MARK, &st) == 0 ? st.st_ino : 0;
}

/* The service: wait for the owner to want SSH, listen while they do, close
 * everything when they stop. Never returns; init respawns it if it dies. */
static void ssh_main(void)
{
    pid_t conn[SSH_MAX_CONN] = {0};
    int ls = -1;
    ino_t fw = 0;
    for (;;) {
        int pid;
        while ((pid = waitpid(-1, NULL, WNOHANG)) > 0)
            for (int i = 0; i < SSH_MAX_CONN; i++)
                if (conn[i] == pid)
                    conn[i] = 0;

        int want = ssh_wanted();
        if (want && ssh_copy_keys() < 1)
            want = 0;
        if (want && ls < 0) {
            const char *bad = ssh_unsafe_dir();
            if (bad) {
                netlog("ssh: %s is writable by others, so tinysshd would "
                       "refuse every key; not listening\n", bad);
                sleep(30);
                continue;
            }
            if (ssh_login() == 0 && ssh_passwd() == 0 && ssh_hostkey() == 0
                && (ls = ssh_listen()) >= 0) {
                fw = ssh_fw_ino();
                ssh_firewall(1);
                netlog("ssh: listening on %d\n", SSH_PORT);
            } else {
                netlog("ssh: cannot start (errno=%d)\n", errno);
                sleep(30);
                continue;
            }
        } else if (!want && ls >= 0) {
            ssh_firewall(0);
            close(ls);
            ls = -1;
            for (int i = 0; i < SSH_MAX_CONN; i++)
                if (conn[i] > 0)
                    kill(-conn[i], SIGTERM);
            netlog("ssh: off\n");
        }
        if (!want) {
            unlink(SSH_HOME "/.ssh/authorized_keys");
            sleep(SSH_POLL_S);
            continue;
        }
        /* net respawned and flushed INPUT: listening behind a dropped rule
         * is SSH unreachable exactly when it is the way in. */
        ino_t now = ssh_fw_ino();
        if (now != fw) {
            fw = now;
            ssh_firewall(1);
            netlog("ssh: filter flushed, port %d admitted again\n", SSH_PORT);
        }

        struct pollfd pf = { .fd = ls, .events = POLLIN };
        if (poll(&pf, 1, SSH_POLL_S * 1000) <= 0)
            continue;
        int c = accept(ls, NULL, NULL);
        if (c < 0)
            continue;
        int slot = -1;
        for (int i = 0; i < SSH_MAX_CONN && slot < 0; i++)
            if (conn[i] == 0)
                slot = i;
        if (slot >= 0) {
            pid_t p = ssh_serve(c);
            if (p > 0)
                conn[slot] = p;
        }
        close(c);
    }
}

static void supervise(void)
{
    signal(SIGTERM, on_term);
    signal(SIGINT, on_term);

    for (;;) {
        if (want_shutdown)
            do_shutdown();

        if (trial_armed && mono_ms() > TRIAL_SECS * 1000L) {
            trial_armed = 0;
            if (trial_pending()) {
                note("trial: unconfirmed after %ds, rebooting\n", TRIAL_SECS);
                do_shutdown();
            }
        }

        /* Reap EVERYTHING, not just our own services: orphans reparent to PID
         * 1 and nobody else will ever collect them. */
        int st;
        pid_t d;
        while ((d = waitpid(-1, &st, WNOHANG)) > 0)
            for (int i = 0; i < nsvc; i++)
                if (svcs[i].pid == d) {
                    svcs[i].pid = -1;
                    if (time(NULL) - svcs[i].started < FAST_EXIT) {
                        if (++svcs[i].fails == 3)
                            note("svc %s failing fast, backing off\n",
                                 svcs[i].name);
                    } else
                        svcs[i].fails = 0;
                }

        time_t now = time(NULL);
        for (int i = 0; i < nsvc; i++) {
            struct svc *s = &svcs[i];
            if (s->pid > 0 || s->gone)
                continue;
            if (now - s->started < svc_backoff(s->fails))
                continue;
            /* Ordering, not just presence: a service with `after` waits for
             * it and keeps waiting, where a missing `req` means give up. */
            if (s->after && access(s->after, F_OK) != 0)
                continue;
            /* Not installed is not a failure to retry: EchoMuse may simply not
             * be on this device yet. Say so once and leave it alone. */
            const char *need = s->req ? s->req : (s->argv ? s->argv[0] : NULL);
            if (need && access(need, F_OK) != 0) {
                note("svc %s absent (%s)\n", s->name, need);
                s->gone = 1;
                continue;
            }
            s->started = now;
            if (!strcmp(s->name, "console"))
                s->pid = start_console();
            else if (!strcmp(s->name, "net")) {
                pid_t p = fork();
                if (p == 0) { net_main(); _exit(0); }
                s->pid = p;
            } else if (!strcmp(s->name, "ssh")) {
                pid_t p = fork();
                if (p == 0) { ssh_main(); _exit(0); }
                s->pid = p;
            } else
                s->pid = spawn(s->argv);
        }
        sleep(1);
    }
}
