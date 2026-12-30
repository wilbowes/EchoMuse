/* Render the boot ring off-target, so the animation can be judged and its
 * invariants checked without flashing a device.
 *
 * The ring is the one part of emOS whose whole purpose is how it LOOKS, and it
 * appears for thirty seconds on hardware that has to be reflashed to change
 * it. So it is driven here instead: init.c is included whole — the animation
 * functions are static — with LEDDIR pointed at a temp file and main renamed.
 * Nothing is reimplemented, so this cannot drift from what the device runs.
 *
 *   cc -O2 -o ringsim ringsim.c && ./ringsim          # frames as text
 *   ./ringsim --check                                 # invariants only
 *
 * Timing is simulated, not slept, so a 30-second boot checks in milliseconds.
 */
/* Headers first: init.c's own includes then no-op behind their guards, so the
 * usleep macro below cannot rewrite unistd.h's prototype. */
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#define LEDDIR "/tmp/emos-ringsim"
#define main   init_main_unused
#define usleep sim_usleep

static void sim_usleep(unsigned us);

#include "init.c"

#undef main
#undef usleep

/* Time is simulated rather than slept, and every frame the animation writes is
 * followed by a sleep — so capturing here catches all of them, including the
 * finale's, without a hook inside the animation itself. */
static void capture(void);
static long sim_now_us;
static void sim_usleep(unsigned us) { capture(); sim_now_us += us; }

/* ── Capture ────────────────────────────────────────────────────────────────*/

#define MAXFR 20000
static struct { unsigned char rgb[LED_N][3]; long t; int head_q, drain; } frames[MAXFR];
static int nframes;
static int boot_frames;       /* frames before the finale begins */
static int handover_frames;   /* frames before the progress display starts */
/* The head position the animation was asked to draw, recorded per frame.
 * Inferring it from brightness works until the head wraps past the top and
 * the trail covers most of the ring, at which point the brightest segment is
 * the head sitting at the BOTTOM and every inference from it is inverted. */
static int cur_head_q, cur_drain;

/* led_write goes to a file; read it back so the check sees exactly the bytes
 * the driver would. */
static void capture(void)
{
    FILE *f = fopen(LEDDIR "/frame", "rb");
    if (!f) return;
    char hex[LED_N * 6 + 1];
    size_t n = fread(hex, 1, LED_N * 6, f);
    fclose(f);
    if (n != LED_N * 6 || nframes >= MAXFR) return;
    for (int i = 0; i < LED_N; i++) {
        int p = (LED_BOTTOM + LED_DIR * i) % LED_N;
        if (p < 0) p += LED_N;
        unsigned r, g, b;
        sscanf(hex + p * 6, "%2x%2x%2x", &r, &g, &b);
        frames[nframes].rgb[i][0] = r;
        frames[nframes].rgb[i][1] = g;
        frames[nframes].rgb[i][2] = b;
    }
    frames[nframes].t = sim_now_us;
    frames[nframes].head_q = cur_head_q;
    frames[nframes].drain = cur_drain;
    nframes++;
}

/* ── A boot, as it actually runs ────────────────────────────────────────────*/

/* The real shape of a boot, measured off EFF on 2026-09-05 from the trail's
 * own timestamps. Milliseconds spent IN each stage before it completes.
 *
 * The guesses these replace were badly wrong in both directions: fsck was
 * assumed to take seconds and takes 36ms, while the final stage — association
 * and DHCP — was assumed to be 900ms and is 27.6 SECONDS, four fifths of the
 * whole boot. Simulating it honestly is the only way the long dwell at the end
 * gets exercised at all.
 */
static const int stage_ms[LED_N] = {
       20,   /*  1 mounts and device nodes */
        8,   /*  2 /system                 */
       36,   /*  3 fsck /data              */
        7,   /*  4 /data                   */
        4,   /*  5 /etc                    */
       12,   /*  6 last_kmsg               */
      572,   /*  7 busybox applets         */
       37,   /*  8 USB gadget              */
     1002,   /*  9 console                 */
     3850,   /* 10 wlan0 exists            */
        0,   /* 11 associating — same millisecond as 10 */
    27628,   /* 12 carrier and an address  */
};
/* start_pos is where the kernel's orbit had reached when we claimed the ring;
 * 7 is simply a mid-ring value, since it can be anything. */
static void run_boot(int fail_at, int start_pos)
{
    ledst = calloc(1, sizeof *ledst);
    ledst->mode = ANIM_RUN;
    bootstep = 0;

    int head_q = 0, still = 0, drain = 0;
    struct netwait nw = {0};

    /* No wind-in to model: anim_claim waits for the orbit to reach the bottom
     * before taking the ring, so our head always starts there. The handover
     * fade IS modelled — it is the transition the whole design turns on. */
    (void)start_pos;
    anim_handover();
    handover_frames = nframes;

    for (int s = 0; s < LED_N; s++) {
        int ticks = stage_ms[s] / TICK_MS;
        for (int k = 0; k < ticks; k++) {
            int was = head_q;
            head_q = head_advance(head_q, ledst->stage);
            still = (head_q - was >= SUB / 32) ? 0 : still + 1;
            /* Stage 12 is net_main's loop: one net_wait every 5 s. */
            if (s == LED_N - 1 && k % (5000 / TICK_MS) == 0) {
                net_wait(&nw, 0, 0);
                ledst->drain = wait_drain(nw.turns);
            }
            drain = drain_advance(drain, ledst->drain);
            cur_head_q = head_q;
            cur_drain = drain;
            anim_render(head_q, still, 0, 1, drain);
            sim_usleep(TICK_MS * 1000);
        }
        if (fail_at == s + 1) {
            for (int k = 0; k < 30; k++) {
                cur_head_q = head_q;
                anim_render(head_q, still, 1, 1, drain);
                sim_usleep(TICK_MS * 1000);
            }
            return;
        }
        led_step();
    }
    /* The invariants below describe the PROGRESS phase. The finale
     * deliberately breaks two of them — it lights the whole ring in the head
     * colour and then takes it to white — so it is measured separately rather
     * than folded in, which is what made these read as failures at first. */
    boot_frames = nframes;
    anim_finale(still, drain);
    capture();   /* the finale's last frame is black and has no sleep after it */
}

/* ── Output ────────────────────────────────────────────────────────────────*/

static const char *ramp = ".:-=+*#%@";

/* Gamma-corrected, because the eye is not linear and neither is an LED at low
 * drive: a 0x30 blue that computes to 4% of full luminance is plainly visible
 * on the ring. Rendering the ramp linearly showed the dark blue trail as
 * blank, which would have had me brightening a trail that is probably fine. */
static void show(void)
{
    for (int i = 0; i < nframes; i++) {
        printf("%6ldms ", frames[i].t / 1000);
        for (int p = 0; p < LED_N; p++) {
            const unsigned char *c = frames[i].rgb[p];
            int lum = (c[0] * 30 + c[1] * 59 + c[2] * 11) / 100;
            int red = c[0] > 100 && c[2] < 60;
            if (!lum) { putchar(' '); continue; }
            int v = (int)(pow(lum / 255.0, 1 / 2.2) * 8.999);
            putchar(red ? 'R' : ramp[v]);
        }
        printf("\n");
    }
}

/* ── Invariants ────────────────────────────────────────────────────────────*/

static int fails;
static void ck(int ok, const char *what)
{
    printf("%-58s %s\n", what, ok ? "ok" : "FAIL");
    if (!ok) fails++;
}

/* Position of the head: the brightest segment, in logical order. */
static int headpos(int i)
{
    int best = 0, bl = -1;
    for (int p = 0; p < LED_N; p++) {
        const unsigned char *c = frames[i].rgb[p];
        int lum = c[0] * 30 + c[1] * 59 + c[2] * 11;
        if (lum > bl) { bl = lum; best = p; }
    }
    return best;
}

static void check_run(void)
{
    /* The head must never be still for long: that is the entire design goal,
     * and the stages it has to survive are fsck (4.2s) and association (9s). */
    int worst = 0, run = 0;
    for (int i = 1; i < nframes; i++) {
        if (memcmp(frames[i].rgb, frames[i - 1].rgb, sizeof frames[i].rgb) == 0)
            run++;
        else
            run = 0;
        if (run > worst) worst = run;
    }
    printf("longest identical run: %d frames (%dms)\n", worst, worst * TICK_MS);
    ck(worst * TICK_MS < 400, "ring is never still for 400ms");

    /* Progress is monotonic and never overtakes the boot. Wraps excluded: the
     * wind-in legitimately carries the head round past 11 to the bottom. */
    int back = 0;
    for (int i = 1; i < boot_frames; i++)
        if (headpos(i) < headpos(i - 1) && headpos(i - 1) - headpos(i) < LED_N / 2) {
            if (back < 4)
                printf("  backwards at frame %d (%ldms): %d -> %d\n",
                       i, frames[i].t / 1000, headpos(i - 1), headpos(i));
            back++;
        }
    ck(back == 0, "head never travels backwards");

    /* The head is always the brightest thing on the ring. It stopped being so
     * once — a plain cross-fade halved it across two segments and the tail
     * behind it won — and that is the failure that reads as a broken display
     * rather than a wrong one. */
    int dim = 0;
    for (int i = handover_frames; i < boot_frames; i++) {
        int hl = 0, tl = 0;
        for (int p = 0; p < LED_N; p++) {
            const unsigned char *c = frames[i].rgb[p];
            int l = c[0] * 30 + c[1] * 59 + c[2] * 11;
            if (memcmp(c, C_ORBIT, 3) == 0) { if (l > tl) tl = l; }
            else if (l > hl) hl = l;
        }
        if (tl && hl && hl <= tl) dim++;
    }
    ck(dim == 0, "the head is always brighter than the tail");

    /* Unreached segments are exactly the orbit's ground colour. */
    /* "Unreached" means strictly ahead of the head and its glow, measured
     * from the position the animation was actually given. */
    int off = 0;
    for (int i = handover_frames; i < boot_frames; i++) {
        int h = frames[i].head_q / SUB;
        for (int p = h + 2; p < LED_N; p++)
            if (frames[i].rgb[p][0] | frames[i].rgb[p][1] | frames[i].rgb[p][2]) {
                if (off < 4)
                    printf("  frame %d (%ldms) head=%d led %d = %02x%02x%02x\n",
                           i, frames[i].t / 1000, h, p, frames[i].rgb[p][0],
                           frames[i].rgb[p][1], frames[i].rgb[p][2]);
                off++;
            }
    }
    ck(off == 0, "the ring ahead of the head is dark");

    /* A segment the head has left fades from the head down to the trail and
     * never through dark. It once did: the segment behind took the head's glow
     * over black and only became trail when the head reached the next one, so
     * every segment blinked off and back on as the head passed. */
    int dip = 0;
    const int tl = C_ORBIT[0] * 30 + C_ORBIT[1] * 59 + C_ORBIT[2] * 11;
    for (int i = handover_frames; i < boot_frames; i++) {
        int h = frames[i].head_q / SUB, fr = frames[i].head_q % SUB;
        for (int p = 0; p < LED_N && p <= h; p++) {
            if (p == h && fr < SUB / 2)
                continue;                 /* still the head itself */
            if (drained(p, frames[i].drain))
                continue;                 /* the wait taking it, check_wait */
            const unsigned char *c = frames[i].rgb[p];
            if (c[0] * 30 + c[1] * 59 + c[2] * 11 < tl) {
                if (dip < 4)
                    printf("  frame %d (%ldms) head_q=%d led %d = %02x%02x%02x\n",
                           i, frames[i].t / 1000, frames[i].head_q, p,
                           c[0], c[1], c[2]);
                dip++;
            }
        }
    }
    ck(dip == 0, "a segment the head has left never dims below the trail");

    /* The ring must be handed back dark. A ring left lit is the thing the fade
     * exists to prevent — anything shown after this is the firmware's. */
    int lit = 0;
    for (int p = 0; p < LED_N; p++)
        lit |= frames[nframes - 1].rgb[p][0] | frames[nframes - 1].rgb[p][1]
             | frames[nframes - 1].rgb[p][2];
    ck(!lit, "the ring is handed back dark");
}

/* A boot whose network never comes, driven by the real net_wait: the ring runs
 * out from the top as the wait does, and never leaves the throbbing pair. Then
 * the same with the network arriving at every turn in between, where the ring
 * has to fill again without a jump. */
static int lum(const unsigned char *c) { return c[0] * 30 + c[1] * 59 + c[2] * 11; }

static void check_wait(void)
{
    const int parked = (LED_N - 1) * SUB, per = 5000 / TICK_MS;
    struct netwait nw = {0};
    int drain = 0, still = 0, back = 0, order = 0, bottom = 0, uneven = 0, early = -1;

    nframes = 0;
    for (;;) {
        if (net_wait(&nw, 0, 0) & NET_DO_RELEASE)
            break;
        for (int k = 0; k < per; k++) {
            drain = drain_advance(drain, wait_drain(nw.turns));
            anim_render(parked, still++, 0, 1, drain);
            sim_usleep(TICK_MS * 1000);
        }
    }
    for (int i = 0; i < nframes; i++) {
        unsigned char (*f)[3] = frames[i].rgb;
        int dark = 1;
        for (int p = 1; p < LED_N / 2; p++) {
            if (i && lum(f[p]) > lum(frames[i - 1].rgb[p])) back++;
            if (p > 1 && lum(f[p]) > lum(f[p - 1])) order++;
            if (memcmp(f[p], f[LED_N - 1 - p], 3)) uneven++;
            dark &= !lum(f[p]);
        }
        if (dark && early < 0) early = i;
        if (lum(f[0]) <= lum(C_ORBIT) || lum(f[LED_N - 1]) <= lum(C_ORBIT)) bottom++;
    }
    long left = early < 0 ? -1 : (long)(nframes - early) * TICK_MS;
    printf("the ring empties %ldms before a %ldms wait ends\n", left, (long)nframes * TICK_MS);
    ck(nframes > 1000 && nframes < MAXFR, "the whole wait was drawn");
    ck(back == 0, "a waiting ring only empties");
    ck(order == 0, "it empties from the top down");
    ck(uneven == 0, "both sides alike");
    ck(bottom == 0, "the pair at the bottom never goes");
    ck(left >= 0 && left < 5000, "it is empty as the wait ends, not before");

    int jump = 0, whole = 0;
    long slow = 0;
    for (int turn = 1; turn < NET_WAIT_TURNS; turn++) {
        drain = wait_drain(turn);
        nframes = 0;
        anim_render(parked, 40, 0, 1, drain);
        sim_usleep(TICK_MS * 1000);
        long t0 = sim_now_us;
        anim_finale(40, drain);
        if (sim_now_us - t0 > slow) slow = sim_now_us - t0;
        int full = 0;
        for (int i = 1; i < nframes; i++) {
            int all = 1;
            for (int p = 0; p < LED_N; p++) {
                all &= lum(frames[i].rgb[p]) >= lum(C_ORBIT);
                /* Until it is whole again: the sweep steps on purpose. */
                if (!full && frames[i].rgb[p][2] > frames[i - 1].rgb[p][2] + 0x50) jump++;
            }
            full |= all;
        }
        whole += full;
    }
    printf("the slowest finale takes %ldms\n", slow / 1000);
    ck(jump == 0, "a drained ring fills again without a jump");
    ck(whole == NET_WAIT_TURNS - 1, "and is whole before it goes");
    ck(slow < 2900000, "within the 3 s led_end allows it");
}

/* orbit_odd_one and orbit_learn against frames read off real kernels: the
 * head is found whatever the board's blues, and the colours are taken from
 * the ring rather than assumed. */
static void put_frame(const char *hex)
{
    int fd = open(LEDDIR "/frame", O_WRONLY | O_TRUNC);
    ck(fd >= 0 && write(fd, hex, strlen(hex)) == (ssize_t)strlen(hex),
       "the test frame is written");
    if (fd >= 0)
        close(fd);
}

static void check_orbit_join(void)
{
    unsigned char f[LED_N][3];
    static const struct { const char *what, *hex; int odd; } t[] = {
        /* 41C8, 2026-10-25, sampled with boot_animation re-enabled. */
        { "donut orbit, head at physical 9",
          "0000c10000c10000c10000c10000c10000c10000c10000c10000c100ffc10000c10000c1", 9 },
        { "donut orbit, head at physical 0",
          "00ffc10000c10000c10000c10000c10000c10000c10000c10000c10000c10000c10000c1", 0 },
        { "biscuit orbit, head at physical 1",
          "0000ff00ffff0000ff0000ff0000ff0000ff0000ff0000ff0000ff0000ff0000ff0000ff", 1 },
        { "a dark ring",
          "000000000000000000000000000000000000000000000000000000000000000000000000", -1 },
        { "two lit segments",
          "00ffc100ffc10000c10000c10000c10000c10000c10000c10000c10000c10000c10000c1", -1 },
        { "short read", "0000c10000c1", -1 },
    };
    for (size_t i = 0; i < sizeof t / sizeof t[0]; i++) {
        put_frame(t[i].hex);
        int got = frame_read(f) ? orbit_odd_one(f) : -1;
        ck(got == t[i].odd, t[i].what);
    }
    unsigned char ground[3], head[3];
    memcpy(ground, C_ORBIT, 3); memcpy(head, C_HEAD, 3);
    put_frame(t[0].hex);
    orbit_learn();
    ck(C_ORBIT[2] == 0xc1 && C_HEAD[1] == 0xff && C_HEAD[2] == 0xc1,
       "orbit_learn takes the donut's blues off the ring");
    memcpy(C_ORBIT, ground, 3); memcpy(C_HEAD, head, 3);
}

int main(int argc, char **argv)
{
    /* led_write opens the frame O_WRONLY with no O_CREAT, which is correct for
     * a sysfs attribute and means the stand-in has to exist first. It did not,
     * so the first run of this captured nothing and every check below passed
     * on an empty array — hence the count assertion. */
    mkdir(LEDDIR, 0755);
    close(open(LEDDIR "/frame", O_WRONLY | O_CREAT, 0644));

    int check = argc > 1 && !strcmp(argv[1], "--check");
    int fail  = argc > 2 ? atoi(argv[2]) : 0;

    run_boot(fail, argc > 3 ? atoi(argv[3]) : 7);
    if (!check) { show(); return 0; }

    printf("frames=%d simulated=%ldms handover_ends=%d boot_ends=%d\n\n",
           nframes, sim_now_us / 1000, handover_frames, boot_frames);
    ck(nframes > 100, "the animation actually produced frames");
    check_run();
    check_wait();
    check_orbit_join();
    printf("\n%s\n", fails ? "FAILED" : "all ok");
    return fails ? 1 : 0;
}
