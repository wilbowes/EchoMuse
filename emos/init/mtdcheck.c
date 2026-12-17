/* Prove init.c's SLC NAND / MTD helpers parse /proc/mtd and slot_suffix
 * cleanly and read/write boot images intact.
 *
 * init.c is included whole, as trialcheck.c and serialcheck.c do, so this
 * drives the real functions rather than copies.
 *
 *   cc -O2 -Wall -Wextra -o mtdcheck mtdcheck.c && ./mtdcheck
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define LEDDIR      "/tmp/emos-mtdcheck"
#define BOOTDEV     "/tmp/emos-mtdcheck.boot"
#define GOODIMG     "/tmp/emos-mtdcheck.good"
#define BOOTSTATE   "/tmp/emos-mtdcheck.state"
#define TRIALMARK   "/tmp/emos-mtdcheck.pending"
#define ROLLBACKREC "/tmp/emos-mtdcheck.rollback"
#define PROCMTD     "/tmp/emos-mtdcheck.procmtd"
#define main        init_main_unused

#include "init.c"

#undef main

static int failures;

static void check(const char *label, int ok)
{
    if (ok)
        printf("ok    %s\n", label);
    else {
        printf("FAIL  %s\n", label);
        failures++;
    }
}

static void write_synthetic_boot(const char *path, unsigned char fill,
                                 unsigned char id_byte)
{
    /* 1 header page (2048) + 1 kernel page (2048) + 1 ramdisk page (2048) = 6144 */
    unsigned char img[6144];
    memset(img, fill, sizeof img);
    memset(img, 0, 2048);
    memcpy(img, "ANDROID!", 8);
    unsigned ksz = 2000, rsz = 1500, ssz = 0, ps = 2048;
    memcpy(img + 8,  &ksz, 4);
    memcpy(img + 16, &rsz, 4);
    memcpy(img + 24, &ssz, 4);
    memcpy(img + 36, &ps,  4);
    for (int i = 0; i < 20; i++)
        img[576 + i] = (unsigned char)(id_byte + i);
    FILE *f = fopen(path, "wb");
    fwrite(img, 1, sizeof img, f);
    fclose(f);
}

int main(void)
{
    /* 1. cmdline_slot_is_b: exact token-boundary matching. */
    check("slot_suffix=_b is slot B",
          cmdline_slot_is_b("ro androidboot.slot_suffix=_b rootwait") == 1);
    check("slot_suffix=_b at start",
          cmdline_slot_is_b("androidboot.slot_suffix=_b") == 1);
    check("slot_suffix=_b with trailing newline",
          cmdline_slot_is_b("ro androidboot.slot_suffix=_b\n") == 1);
    check("slot_suffix=_a is slot A",
          cmdline_slot_is_b("ro androidboot.slot_suffix=_a rootwait") == 0);
    check("absent slot_suffix defaults to slot A",
          cmdline_slot_is_b("ro rootwait") == 0);
    check("prefixed key is ignored",
          cmdline_slot_is_b("ro xandroidboot.slot_suffix=_b") == 0);
    check("suffix _b2 is not _b",
          cmdline_slot_is_b("ro androidboot.slot_suffix=_b2") == 0);

    /* 2. mtd_find_by_name against a real Crumpet /proc/mtd table. */
    {
        static const char sample_mtd[] =
            "dev:    size   erasesize  name\n"
            "mtd0: 00040000 00040000 \"brhgptpl_0\"\n"
            "mtd9: 00200000 00040000 \"misc\"\n"
            "mtd12: 00500000 00040000 \"tee1\"\n"
            "mtd13: 00f40000 00040000 \"boot_a\"\n"
            "mtd14: 00500000 00040000 \"tee2\"\n"
            "mtd15: 00f40000 00040000 \"boot_b\"\n"
            "mtd16: 00800000 00040000 \"persist\"\n"
            "mtd17: 1bf80000 00040000 \"userdata\"\n";
        FILE *f = fopen(PROCMTD, "w");
        fwrite(sample_mtd, 1, sizeof sample_mtd - 1, f);
        fclose(f);

        char dev[32] = {0};
        unsigned long sz = 0, esz = 0;
        int rc = mtd_find_by_name(PROCMTD, "boot_a", dev, sizeof dev, &sz, &esz);
        check("boot_a resolves to /dev/mtd13",
              rc == 0 && strcmp(dev, "/dev/mtd13") == 0
              && sz == 0x00f40000ul && esz == 0x00040000ul);

        dev[0] = 0; sz = 0; esz = 0;
        rc = mtd_find_by_name(PROCMTD, "boot_b", dev, sizeof dev, &sz, &esz);
        check("boot_b resolves to /dev/mtd15",
              rc == 0 && strcmp(dev, "/dev/mtd15") == 0
              && sz == 0x00f40000ul && esz == 0x00040000ul);

        check("unknown partition returns -1",
              mtd_find_by_name(PROCMTD, "boot_c", dev, sizeof dev, NULL, NULL) == -1);
        check("prefix does not match substring",
              mtd_find_by_name(PROCMTD, "boot", dev, sizeof dev, NULL, NULL) == -1);
        unlink(PROCMTD);
    }

    /* 3. boot_image_len, promote_good, boot_write_from_fd round-trip on files. */
    {
        write_synthetic_boot(BOOTDEV, 0xaa, 0x10);
        unlink(GOODIMG);
        promote_good();
        char id_dev[41] = {0}, id_good[41] = {0};
        check("promote_good copies running boot image to GOODIMG",
              image_id_hex(BOOTDEV, id_dev) == 0
              && image_id_hex(GOODIMG, id_good) == 0
              && strcmp(id_dev, id_good) == 0);

        /* Overwrite BOOTDEV with a second image, then verify boot_write_from_fd
         * restores GOODIMG byte-for-byte. */
        write_synthetic_boot(BOOTDEV, 0x55, 0x40);
        check("overwritten BOOTDEV has a different id",
              image_id_hex(BOOTDEV, id_dev) == 0 && strcmp(id_dev, id_good) != 0);

        int in = open(GOODIMG, O_RDONLY);
        int out = open(BOOTDEV, O_RDWR);
        long len = boot_image_len(in);
        check("boot_image_len matches synthetic 6144-byte image", len == 6144);
        int wrc = boot_write_from_fd(out, in, len);
        close(in);
        close(out);
        check("boot_write_from_fd restores GOODIMG cleanly",
              wrc == 0 && image_id_hex(BOOTDEV, id_dev) == 0
              && strcmp(id_dev, id_good) == 0);

        unlink(BOOTDEV);
        unlink(GOODIMG);
    }

    /* 4. Amazon rolling BCB scanner and slot activation logic. */
    {
        const unsigned esz = 4096;
        unsigned char *blocks = malloc(8 * esz);
        memset(blocks, 0xff, 8 * esz);
        /* Place a valid BCB in block 5: slot_a=0x7f, slot_b=0xfe (b active? no, a=15, b=14). */
        unsigned char *b5 = blocks + 5 * esz;
        memset(b5, 0x00, 0x380);
        memcpy(b5 + 0x360, "\0ABB\1", 5);
        b5[0x365] = 0x7f;
        b5[0x366] = 0xfe;

        int is_bad[8] = {0, 0, 0, 0, 0, 0, 1, 0}; /* block 6 bad! */
        int valid[8] = {0}, chosen = -1, spare = -1;
        int rc = bcb_rr_scan_buf(blocks, esz, is_bad, 8, &chosen, valid, &spare);
        check("bcb_rr_scan_buf finds block 5 and skips bad block 6 to spare 7",
              rc == 0 && chosen == 5 && valid[5] == 1 && spare == 7);

        bcb_apply_activate(b5, 1); /* activate slot b */
        check("bcb_apply_activate(b) sets slot_b=0x7f and demotes slot_a to 0x7e",
              b5[0x366] == 0x7f && b5[0x365] == 0x7e);

        bcb_apply_activate(b5, 0); /* activate slot a */
        check("bcb_apply_activate(a) sets slot_a=0x7f and demotes slot_b to 0x7e",
              b5[0x365] == 0x7f && b5[0x366] == 0x7e);

        /* No valid block -> fails closed. */
        memset(blocks, 0xff, 8 * esz);
        rc = bcb_rr_scan_buf(blocks, esz, is_bad, 8, &chosen, valid, &spare);
        check("bcb_rr_scan_buf refuses when no valid BCB exists", rc == -1);
        free(blocks);
    }

    if (failures) {
        printf("\n%d FAILED\n", failures);
        return 1;
    }
    printf("\nall mtd checks passed\n");
    return 0;
}
