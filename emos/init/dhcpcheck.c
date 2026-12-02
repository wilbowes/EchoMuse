/* Prove init.c's DHCP client tries both reply modes, and knows when it bound
 * (#1163, #714).
 *
 * Both failures are silent on hardware: an Echo whose network never delivers
 * the reply mode it asked for sits associated with no address, and a WiFi
 * change to that network is reverted as "no IP". dhcp_broadcast() decides -B
 * per udhcpc start; the hook's marker says whether that start got a lease
 * (has_ip() cannot: the previous network's address stays on wlan0).
 *
 * init.c is included whole, as dnscheck.c and trialcheck.c do, so this drives
 * the real functions. The hook runs in a real shell with a fake busybox.
 *
 *   cc -O2 -o dhcpcheck dhcpcheck.c && ./dhcpcheck
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/stat.h>

#define LEDDIR       "/tmp/emos-dhcpcheck"
#define UDHCPC_DNS   "/tmp/emos-dhcpcheck.dns"
#define UDHCPC_BOUND "/tmp/emos-dhcpcheck.bound"
#define main         init_main_unused

#include "init.c"

#undef main

static int failures;

static void expect(const char *label, int ok)
{
    printf("%s  %s\n", ok ? "ok   " : "FAIL ", label);
    if (!ok)
        failures++;
}

static void hook(const char *event)
{
    char cmd[256];
    snprintf(cmd, sizeof cmd, "interface=wlan0 ip=10.99.0.9 subnet=255.255.255.0 "
             "router=10.99.0.1 dns=10.99.0.1 sh /tmp/emos-dhcpcheck.sh %s", event);
    if (system(cmd) == -1)
        failures++;
}

int main(void)
{
    /* --- dhcp_broadcast(fails, last) --------------------------------------- */
    expect("first start asks for broadcast, as every device did before",
           dhcp_broadcast(0, -1) == 1);
    expect("no lease: the second start asks for unicast", dhcp_broadcast(1, -1) == 0);
    expect("and the third goes back to broadcast", dhcp_broadcast(2, -1) == 1);
    expect("unicast bound last: the next start begins unicast", dhcp_broadcast(0, 0) == 0);
    expect("then tries broadcast if that fails", dhcp_broadcast(1, 0) == 1);
    expect("broadcast bound last: begins broadcast", dhcp_broadcast(0, 1) == 1);
    expect("a stray non-zero `last` means broadcast", dhcp_broadcast(0, 7) == 1);

    /* Whatever happened before, any two consecutive starts try both modes:
     * the property the 20s WiFi-change window depends on. */
    int both = 1;
    for (int last = -1; last <= 1; last++)
        for (int k = 0; k < 64; k++)
            if (dhcp_broadcast(k, last) == dhcp_broadcast(k + 1, last))
                both = 0;
    expect("any two consecutive starts try both modes", both);

    /* --- the argv init runs: one -B in one list, none in the other ---------- */
    {
        /* The lists are locals of net_main, so the source is read. */
        FILE *f = fopen("init.c", "r");
        char buf[1 << 20];
        size_t n = f ? fread(buf, 1, sizeof buf - 1, f) : 0;
        if (f) fclose(f);
        buf[n] = 0;
        expect("init.c readable (run from emos/init)", n > 0);
        expect("broadcast argv gives up after 3 discovers 2s apart",
               strstr(buf, "\"/sbin/udhcpc\", \"-B\", \"-f\", \"-n\", \"-t\", \"3\", \"-T\", \"2\",") != NULL);
        expect("unicast argv is the same without -B",
               strstr(buf, "\"/sbin/udhcpc\", \"-f\", \"-n\", \"-t\", \"3\", \"-T\", \"2\",") != NULL);
    }

    /* --- the hook's lease marker ------------------------------------------ */
    {
        char script[1024];
        const char *bb = "/tmp/emos-dhcpcheck.bb";
        static const char fake[] = "#!/bin/sh\n[ \"$1\" = mv ] && { shift; exec mv \"$@\"; }\nexit 0\n";
        FILE *f = fopen(bb, "w");
        fwrite(fake, 1, sizeof fake - 1, f);
        fclose(f);
        chmod(bb, 0755);
        int sl = udhcpc_hook(script, sizeof script, bb);
        f = fopen("/tmp/emos-dhcpcheck.sh", "w");
        fwrite(script, 1, (size_t)sl, f);
        fclose(f);

        static const char *const quiet[] = { "deconfig", "leasefail", "nak", NULL };
        int none = 1;
        for (int i = 0; quiet[i]; i++) {
            unlink(UDHCPC_BOUND);
            hook(quiet[i]);
            if (access(UDHCPC_BOUND, F_OK) == 0)
                none = 0;
        }
        expect("deconfig, leasefail and nak make no marker", none);
        unlink(UDHCPC_BOUND);
        hook("bound");
        expect("bound makes the marker", access(UDHCPC_BOUND, F_OK) == 0);
        unlink(UDHCPC_BOUND);
        hook("renew");
        expect("renew makes the marker", access(UDHCPC_BOUND, F_OK) == 0);
        unlink(UDHCPC_BOUND);
        unlink(UDHCPC_DNS);
    }

    printf(failures ? "\n%d failure(s)\n" : "\ndhcpcheck: all ok\n", failures);
    return failures != 0;
}
