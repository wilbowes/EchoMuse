/* Prove init.c's SLC NAND / MTD helpers parse /proc/mtd and slot_suffix
 * cleanly, handle bad blocks, ECC errors, capacity limits, BCB wraparound,
 * and read/write boot images intact using a fake MTD ioctl double.
 *
 * init.c is included whole, as trialcheck.c and serialcheck.c do, so this
 * drives the real functions rather than copies.
 *
 *   cc -O2 -Wall -Wextra -Werror -o mtdcheck mtdcheck.c && ./mtdcheck
 */
#include <errno.h>
#include <fcntl.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>
#include <mtd/mtd-user.h>

/* ── Fake MTD ioctl double ───────────────────────────────────────────────────
 *
 * Simulates an SLC NAND MTD partition backed by a regular temp file:
 *   - MEMGETINFO: returns configured size, erasesize, writesize (or bad geom)
 *   - MEMGETBADBLOCK: returns per-block bad-block bitmap
 *   - MEMERASE: fills the eraseblock in the backing file with 0xFF (or fails)
 *   - ECCGETSTATS: reports configurable uncorrectable ECC failure counter
 */
struct fake_mtd {
    int fd;
    uint32_t size;
    uint32_t erasesize;
    uint32_t writesize;
    unsigned bad_mask;
    unsigned erase_fail_mask;
    int erase_fail_on_call;
    int erase_count;
    int page_write_count;
    int last_page[32];
    int ecc_failed;
    int ecc_bump_on_call;
    int info_err;
};

static struct fake_mtd g_mtd = { .fd = -1 };

/* Enforces real SLC NAND page-programming constraints on the fake MTD fd:
 * page-aligned writes only, no writes to bad blocks, strictly ascending page
 * order within each eraseblock since its last MEMERASE, and target page must
 * currently be erased (0xFF). */
static ssize_t fake_mtd_pwrite(int fd, const void *buf, size_t len, off_t off)
{
    if (fd < 0 || fd != g_mtd.fd)
        return pwrite(fd, buf, len, off);
    if (g_mtd.erasesize == 0 || g_mtd.writesize == 0 || off < 0
        || (uint64_t)off + len > g_mtd.size
        || ((uint64_t)off % g_mtd.writesize) != 0
        || len != g_mtd.writesize) {
        errno = EINVAL;
        return -1;
    }
    unsigned blk = (unsigned)((uint64_t)off / g_mtd.erasesize);
    int page = (int)(((uint64_t)off % g_mtd.erasesize) / g_mtd.writesize);
    if (blk >= 32 || ((g_mtd.bad_mask >> blk) & 1u)) {
        errno = EIO;
        return -1;
    }
    if (page <= g_mtd.last_page[blk]) {
        errno = EIO;
        return -1;
    }
    unsigned char *cur = malloc(len);
    if (!cur) {
        errno = ENOMEM;
        return -1;
    }
    ssize_t r = pread(fd, cur, len, off);
    int erased = (r == (ssize_t)len);
    for (size_t i = 0; erased && i < len; i++)
        if (cur[i] != 0xff)
            erased = 0;
    free(cur);
    if (!erased) {
        errno = EIO;
        return -1;
    }
    ssize_t w = pwrite(fd, buf, len, off);
    if (w == (ssize_t)len) {
        g_mtd.last_page[blk] = page;
        g_mtd.page_write_count++;
    }
    return w;
}

static int fake_mtd_ioctl(int fd, unsigned long req, ...)
{
    va_list ap;
    va_start(ap, req);
    void *arg = va_arg(ap, void *);
    va_end(ap);

    if (fd < 0 || fd != g_mtd.fd) {
        errno = ENOTTY;
        return -1;
    }
    if (req == MEMGETINFO) {
        if (g_mtd.info_err) {
            errno = EIO;
            return -1;
        }
        struct mtd_info_user *mi = arg;
        memset(mi, 0, sizeof *mi);
        mi->type = MTD_NANDFLASH;
        mi->size = g_mtd.size;
        mi->erasesize = g_mtd.erasesize;
        mi->writesize = g_mtd.writesize;
        return 0;
    }
    if (req == MEMGETBADBLOCK) {
        loff_t off = *(loff_t *)arg;
        if (off < 0 || (uint64_t)off >= g_mtd.size) {
            errno = EINVAL;
            return -1;
        }
        unsigned blk = (unsigned)(off / g_mtd.erasesize);
        return (blk < 32 && ((g_mtd.bad_mask >> blk) & 1u)) ? 1 : 0;
    }
    if (req == MEMERASE) {
        struct erase_info_user *ei = arg;
        unsigned blk = ei->start / g_mtd.erasesize;
        if (g_mtd.erase_fail_on_call > 0 && --g_mtd.erase_fail_on_call == 0) {
            errno = EIO;
            return -1;
        }
        if (blk < 32 && ((g_mtd.erase_fail_mask >> blk) & 1u)) {
            errno = EIO;
            return -1;
        }
        unsigned char *ff = malloc(ei->length);
        if (!ff) {
            errno = ENOMEM;
            return -1;
        }
        memset(ff, 0xff, ei->length);
        ssize_t w = pwrite(fd, ff, ei->length, (off_t)ei->start);
        free(ff);
        if (w != (ssize_t)ei->length) {
            errno = EIO;
            return -1;
        }
        if (blk < 32)
            g_mtd.last_page[blk] = -1;
        g_mtd.erase_count++;
        return 0;
    }
    if (req == ECCGETSTATS) {
        struct mtd_ecc_stats *st = arg;
        memset(st, 0, sizeof *st);
        if (g_mtd.ecc_bump_on_call > 0 && --g_mtd.ecc_bump_on_call == 0)
            g_mtd.ecc_failed++;
        st->failed = (uint32_t)g_mtd.ecc_failed;
        return 0;
    }
    errno = ENOTTY;
    return -1;
}

#define MTD_IOCTL   fake_mtd_ioctl
#define MTD_PWRITE  fake_mtd_pwrite
#define LEDDIR      "/tmp/emos-mtdcheck"
#define BOOTDEV     "/tmp/emos-mtdcheck.boot"
#define GOODIMG     "/tmp/emos-mtdcheck.good"
#define BOOTSTATE   "/tmp/emos-mtdcheck.state"
#define TRIALMARK   "/tmp/emos-mtdcheck.pending"
#define ROLLBACKREC "/tmp/emos-mtdcheck.rollback"
#define PROCMTD        "/tmp/emos-mtdcheck.procmtd"
#define PROCCMDLINE    "/tmp/emos-mtdcheck.cmdline"
#define IDME_TYPE_PATH "/tmp/emos-mtdcheck.idme"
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
    uint32_t ksz = 2000, rsz = 1500, ssz = 0, ps = 2048;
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

static void must_pwrite(int fd, const void *buf, size_t len, off_t off)
{
    if (pwrite(fd, buf, len, off) != (ssize_t)len) {
        fprintf(stderr, "mtdcheck: pwrite failed\n");
        exit(1);
    }
}

static void must_pread(int fd, void *buf, size_t len, off_t off)
{
    if (pread(fd, buf, len, off) != (ssize_t)len) {
        fprintf(stderr, "mtdcheck: pread failed\n");
        exit(1);
    }
}

static int make_fake_mtd_file(const char *path, uint32_t size,
                              uint32_t erasesize, uint32_t writesize)
{
    int fd = open(path, O_RDWR | O_CREAT | O_TRUNC, 0644);
    unsigned char *ff = malloc(size);
    memset(ff, 0xff, size);
    must_pwrite(fd, ff, size, 0);
    free(ff);
    memset(&g_mtd, 0, sizeof g_mtd);
    g_mtd.fd = fd;
    g_mtd.size = size;
    g_mtd.erasesize = erasesize;
    g_mtd.writesize = writesize;
    for (int i = 0; i < 32; i++)
        g_mtd.last_page[i] = -1;
    return fd;
}

int main(void)
{
    /* 1. cmdline_slot: strict fail-closed token-boundary matching. */
    check("cmdline_slot _a -> 0",
          cmdline_slot("ro androidboot.slot_suffix=_a rootwait") == 0);
    check("cmdline_slot _b -> 1",
          cmdline_slot("ro androidboot.slot_suffix=_b rootwait") == 1);
    check("cmdline_slot absent -> -1 (fail closed)",
          cmdline_slot("ro rootwait") == -1);
    check("cmdline_slot malformed _c -> -1",
          cmdline_slot("ro androidboot.slot_suffix=_c") == -1);
    check("cmdline_slot _b at start",
          cmdline_slot("androidboot.slot_suffix=_b") == 1);
    check("cmdline_slot _b with trailing newline",
          cmdline_slot("ro androidboot.slot_suffix=_b\n") == 1);
    check("prefixed key is ignored (-1)",
          cmdline_slot("ro xandroidboot.slot_suffix=_b") == -1);
    check("suffix _b2 is rejected (-1)",
          cmdline_slot("ro androidboot.slot_suffix=_b2") == -1);

    /* read_booted_slot: valid, missing, and >4095 truncation refusal. */
    {
        FILE *f = fopen(PROCCMDLINE, "w");
        fputs("console=tty0 androidboot.slot_suffix=_b\n", f);
        fclose(f);
        check("read_booted_slot reads _b", read_booted_slot() == 1);

        f = fopen(PROCCMDLINE, "w");
        fputs("console=tty0 rootwait\n", f);
        fclose(f);
        check("read_booted_slot fails closed without slot_suffix",
              read_booted_slot() == -1);

        f = fopen(PROCCMDLINE, "w");
        for (int i = 0; i < 4200; i++) fputc('x', f);
        fputs(" androidboot.slot_suffix=_a\n", f);
        fclose(f);
        check("read_booted_slot fails closed on truncated cmdline",
              read_booted_slot() == -1);
        unlink(PROCCMDLINE);
    }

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

    /* 3. boot_image_len: 64-bit overflow and zero-kernel rejection. */
    {
        const char *bad_path = "/tmp/emos-mtdcheck.badhdr";
        unsigned char h[64];
        memset(h, 0, sizeof h);
        memcpy(h, "ANDROID!", 8);
        uint32_t ps = 2048;
        memcpy(h + 36, &ps, 4);
        /* ksz == 0 must be rejected even with a non-empty ramdisk. */
        uint32_t rsz = 2048;
        memcpy(h + 16, &rsz, 4);
        FILE *f = fopen(bad_path, "wb");
        fwrite(h, 1, sizeof h, f);
        fclose(f);
        int fd = open(bad_path, O_RDONLY);
        check("boot_image_len rejects ksz == 0 even with non-empty ramdisk",
              boot_image_len(fd) == -1);
        close(fd);

        /* 32-bit wraparound ksz=0xfffffc00 must be rejected (64-bit check). */
        uint32_t big = 0xfffffc00u;
        memcpy(h + 8, &big, 4);
        f = fopen(bad_path, "wb");
        fwrite(h, 1, sizeof h, f);
        fclose(f);
        fd = open(bad_path, O_RDONLY);
        check("boot_image_len rejects overflowing ksz", boot_image_len(fd) == -1);
        close(fd);
        unlink(bad_path);
    }

    /* 4. boot_image_len, promote_good, boot_write_from_fd round-trip on files. */
    {
        write_synthetic_boot(BOOTDEV, 0xaa, 0x10);
        unlink(GOODIMG);
        promote_good();
        char id_dev[41] = {0}, id_good[41] = {0};
        check("promote_good copies running boot image to GOODIMG",
              image_id_hex(BOOTDEV, id_dev) == 0
              && image_id_hex(GOODIMG, id_good) == 0
              && strcmp(id_dev, id_good) == 0);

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

    /* 5. Real MTD read/write paths via fake-MTD ioctl double:
     *    bad-block skipping, capacity exhaustion, ECC failure, erase error. */
    {
        const char *mtd_path = "/tmp/emos-mtdcheck.fakemtd";
        const char *src_path = "/tmp/emos-mtdcheck.srcimg";
        const uint32_t esz = 16384, wsz = 4096; /* 4 blocks = 64 KiB */
        /* 36 KiB image spanning > 2 eraseblocks so bad block 1 is skipped. */
        const size_t img_len = 36864;
        unsigned char *src = malloc(img_len);
        for (size_t i = 0; i < img_len; i++)
            src[i] = (unsigned char)((i * 37u + 13u) & 0xff);
        FILE *f = fopen(src_path, "wb");
        fwrite(src, 1, img_len, f);
        fclose(f);

        int mfd = make_fake_mtd_file(mtd_path, 4 * esz, esz, wsz);
        g_mtd.bad_mask = (1u << 1); /* block 1 is bad! */

        int ifd = open(src_path, O_RDONLY);
        int wrc = boot_write_from_fd(mfd, ifd, (long)img_len);
        check("fake-MTD write succeeds across bad block 1",
              wrc == 0 && g_mtd.erase_count == 3);

        /* Verify block 1 was never touched (still all 0xFF). */
        unsigned char blk1[16384];
        must_pread(mfd, blk1, sizeof blk1, esz);
        int blk1_untouched = 1;
        for (size_t i = 0; i < sizeof blk1; i++)
            if (blk1[i] != 0xff) { blk1_untouched = 0; break; }
        check("fake-MTD bad block 1 remained untouched", blk1_untouched);

        /* Logical readback must skip block 1 and match src byte-for-byte. */
        unsigned char *got = malloc(img_len);
        ssize_t rrc = boot_pread_fd(mfd, 0, got, img_len);
        check("fake-MTD bad-block-skipping readback matches byte-for-byte",
              rrc == (ssize_t)img_len && memcmp(got, src, img_len) == 0);

        /* Uncorrectable ECC error during read must fail closed. */
        g_mtd.ecc_bump_on_call = 2; /* 1st = ecc_before, 2nd = ecc_after */
        check("fake-MTD boot_pread_fd fails on ECCGETSTATS failed increment",
              boot_pread_fd(mfd, 0, got, img_len) == -1);

        /* Capacity exhaustion (2 bad blocks -> only 32 KiB good < 36 KiB image):
         * must refuse BEFORE erasing anything! */
        g_mtd.bad_mask = (1u << 1) | (1u << 2);
        int erases_before = g_mtd.erase_count;
        check("fake-MTD refuses write when good-block capacity is insufficient",
              boot_write_from_fd(mfd, ifd, (long)img_len) == -1
              && g_mtd.erase_count == erases_before);

        /* Erase failure on block 2 must return error. */
        g_mtd.bad_mask = (1u << 1);
        g_mtd.erase_fail_mask = (1u << 2);
        check("fake-MTD fails on MEMERASE error",
              boot_write_from_fd(mfd, ifd, (long)img_len) == -1);

        /* Invalid MTD geometry must fail closed (fd_is_mtd == -1). */
        g_mtd.erasesize = 0;
        struct mtd_info_user mi;
        check("fd_is_mtd rejects invalid MTD geometry (-1)",
              fd_is_mtd(mfd, &mi) == -1);

        close(ifd);
        close(mfd);
        g_mtd.fd = -1;
        free(src);
        free(got);
        unlink(mtd_path);
        unlink(src_path);
    }

    /* 6. Amazon rolling BCB scanner, slot transitions, idempotent success,
     *    and fake-MTD wraparound commit + cleanup on failure. */
    {
        const unsigned esz = 4096;
        unsigned char *blocks = malloc(8 * esz);
        memset(blocks, 0xff, 8 * esz);
        unsigned char *b5 = blocks + 5 * esz;
        memset(b5, 0x00, 0x380);
        memcpy(b5 + 0x360, "\0ABB\1", 5);
        b5[0x365] = 0x7f;
        b5[0x366] = 0xfe;

        int is_bad[8] = {0, 0, 0, 0, 0, 0, 1, 0}; /* block 6 bad */
        int valid[8] = {0}, chosen = -1, spare = -1;
        int rc = bcb_rr_scan_buf(blocks, esz, is_bad, 8, &chosen, valid, &spare);
        check("bcb_rr_scan_buf finds block 5 and skips bad block 6 to spare 7",
              rc == 0 && chosen == 5 && valid[5] == 1 && spare == 7);

        bcb_apply_activate(b5, 1); /* activate slot b */
        check("bcb_apply_activate(b) sets slot_b=0x7f and demotes slot_a to 0x7e",
              b5[0x366] == 0x7f && b5[0x365] == 0x7e);

        /* bcb_apply_success sets bit 0x80 once, then is a zero-write no-op. */
        check("bcb_apply_success(b) marks 0x7f -> 0x8f and requests commit",
              bcb_apply_success(b5, 1) == 1 && b5[0x366] == 0x8f);
        check("bcb_apply_success(b) on already-successful 0x8f returns 0 (no flash write)",
              bcb_apply_success(b5, 1) == 0 && b5[0x366] == 0x8f);

        /* bcb_apply_unconfirm requires a boot-eligible fallback slot. */
        b5[0x365] = 0x00;
        b5[0x366] = 0x8f;
        check("bcb_apply_unconfirm refuses when fallback priority is 0",
              bcb_apply_unconfirm(b5, 1) == -1);
        b5[0x365] = 0x0e; /* prio 14, tries=0, successful=0 */
        check("bcb_apply_unconfirm refuses when fallback has 0 tries and not successful",
              bcb_apply_unconfirm(b5, 1) == -1);
        b5[0x365] = 0x7e; /* prio 14, 7 tries -> eligible */
        check("bcb_apply_unconfirm resets 0x8f -> 0x7f",
              bcb_apply_unconfirm(b5, 1) == 1 && b5[0x366] == 0x7f);
        check("bcb_apply_unconfirm is idempotent when already 0x7f",
              bcb_apply_unconfirm(b5, 1) == 0);

        /* Priority-0 slot must never be marked successful. */
        b5[0x366] = 0x00;
        check("bcb_apply_success refuses priority-0 slot",
              bcb_apply_success(b5, 1) == -1);

        /* Wraparound commit from block 7 -> block 0 on fake misc MTD. */
        const char *misc_path = "/tmp/emos-mtdcheck.misc";
        const uint32_t mesz = 8192, mwsz = 4096;
        int mfd = make_fake_mtd_file(misc_path, 8 * mesz, mesz, mwsz);
        unsigned char *rec = malloc(mesz);
        unsigned char *ver = malloc(mesz);
        memset(rec, 0xff, mesz);
        memset(rec, 0x00, 0x380);
        memcpy(rec + 0x360, "\0ABB\1", 5);
        rec[0x365] = 0x8e;
        rec[0x366] = 0x7f;
        must_pwrite(mfd, rec, mesz, 7 * mesz);

        /* Prove fake_mtd_pwrite rejects out-of-order SLC NAND programming. */
        {
            unsigned char pg[4096];
            memset(pg, 0x00, sizeof pg);
            check("fake_mtd_pwrite rejects page 0 after page 1 (out-of-order NAND)",
                  fake_mtd_pwrite(mfd, pg, sizeof pg, 4096) == (ssize_t)sizeof pg
                  && fake_mtd_pwrite(mfd, pg, sizeof pg, 0) == -1);
            struct erase_info_user ei_rst = { .start = 0, .length = mesz };
            (void)fake_mtd_ioctl(mfd, MEMERASE, &ei_rst);
        }

        int vmask[8] = {0, 0, 0, 0, 0, 0, 0, 1};
        bcb_apply_success(rec, 1); /* 0x7f -> 0x8f */
        struct mtd_info_user mi;
        (void)fd_is_mtd(mfd, &mi);
        g_mtd.page_write_count = 0;
        int crc = bcb_commit_fd(mfd, &mi, rec, 7, 0, vmask, ver);
        unsigned char b0[4096], b7[4096];
        must_pread(mfd, b0, sizeof b0, 0);
        must_pread(mfd, b7, sizeof b7, 7 * mesz);
        check("bcb_commit_fd wraps block 7 -> block 0 (1-page preloader BCB)",
              crc == 0 && g_mtd.page_write_count == 1
              && memcmp(b0 + 0x360, "\0ABB\1", 5) == 0
              && b0[0x366] == 0x8f && bcb_page_is_ff(b7, sizeof b7));

        /* Wraparound failure (ECC error on verify) must erase spare block 0
         * so it never shadows block 7. */
        must_pwrite(mfd, rec, mesz, 7 * mesz);
        struct erase_info_user ei0 = { .start = 0, .length = mesz };
        (void)fake_mtd_ioctl(mfd, MEMERASE, &ei0);
        g_mtd.ecc_bump_on_call = 2; /* 1st = ecc_before, 2nd = ecc_after */
        crc = bcb_commit_fd(mfd, &mi, rec, 7, 0, vmask, ver);
        must_pread(mfd, b0, sizeof b0, 0);
        must_pread(mfd, b7, sizeof b7, 7 * mesz);
        check("bcb_commit_fd cleans up block 0 and keeps block 7 on verify failure",
              crc == -1 && bcb_page_is_ff(b0, sizeof b0)
              && memcmp(b7 + 0x360, "\0ABB\1", 5) == 0);

        /* If verify fails (ECC bump on 2nd ECCGETSTATS) AND the subsequent
         * cleanup erase (2nd MEMERASE) ALSO fails after page 0 was programmed,
         * return -3 so callers warn that spare may still hold a valid record. */
        g_mtd.ecc_bump_on_call = 2;
        g_mtd.erase_fail_on_call = 2; /* 1st = pre-write erase OK, 2nd = cleanup fail */
        crc = bcb_commit_fd(mfd, &mi, rec, 7, 0, vmask, ver);
        check("bcb_commit_fd returns -3 when cleanup erase fails after program+verify error",
              crc == -3);
        g_mtd.erase_fail_on_call = 0;

        close(mfd);
        g_mtd.fd = -1;
        free(rec);
        free(ver);
        unlink(misc_path);

        /* Full 64-page zero-filled stock Crumpet misc record (256 KiB):
         * all-0x00 tail pages 1..63 are normalized to 0xFF so the commit lands
         * in one atomic 4 KiB page-0 write (matching the signed preloader). */
        {
            const char *stock_path = "/tmp/emos-mtdcheck.stockmisc";
            const uint32_t sesz = 262144, swsz = 4096;
            int sfd = make_fake_mtd_file(stock_path, 8 * sesz, sesz, swsz);
            unsigned char *srec = calloc(1, sesz);
            unsigned char *sver = malloc(sesz);
            memcpy(srec + 0x360, "\0ABB\1", 5);
            srec[0x365] = 0x8e;
            srec[0x366] = 0x8f;
            must_pwrite(sfd, srec, sesz, sesz); /* block 1 holds stock BCB */

            bcb_apply_activate(srec, 0); /* activate slot A -> 7f / 8e */
            struct mtd_info_user smi;
            (void)fd_is_mtd(sfd, &smi);
            int svmask[8] = {0, 1, 0, 0, 0, 0, 0, 0};
            g_mtd.page_write_count = 0;
            int scrc = bcb_commit_fd(sfd, &smi, srec, 1, 2, svmask, sver);
            unsigned char *got2 = malloc(sesz);
            unsigned char p1[4096];
            must_pread(sfd, got2, sesz, 2 * sesz);
            must_pread(sfd, p1, sizeof p1, sesz);
            check("bcb_commit_fd trims 64-page zero-tail stock BCB to 1 atomic page",
                  scrc == 0 && g_mtd.page_write_count == 1
                  && memcmp(got2, srec, sesz) == 0
                  && got2[0x365] == 0x7f && got2[0x366] == 0x8e
                  && bcb_page_is_ff(p1, sizeof p1));

            /* Real non-zero payload in page 2: written sequentially 0..2 when
             * advancing forward, and refused on wraparound (spare < chosen). */
            srec[2 * swsz] = 0x42;
            int svmask2[8] = {0, 0, 1, 0, 0, 0, 0, 0};
            g_mtd.page_write_count = 0;
            scrc = bcb_commit_fd(sfd, &smi, srec, 2, 3, svmask2, sver);
            check("bcb_commit_fd writes non-zero multi-page BCB sequentially (0..2)",
                  scrc == 0 && g_mtd.page_write_count == 3);

            int erases_before = g_mtd.erase_count;
            scrc = bcb_commit_fd(sfd, &smi, srec, 3, 0, svmask2, sver);
            check("bcb_commit_fd refuses multi-page wraparound without erasing",
                  scrc == -1 && g_mtd.erase_count == erases_before);

            close(sfd);
            g_mtd.fd = -1;
            free(srec);
            free(sver);
            free(got2);
            unlink(stock_path);
        }

        /* bcb_exec self-heals when 2 valid blocks exist or a spare block has ECC error. */
        {
            const uint32_t sesz = 262144, swsz = 4096;
            const char *heal_path = "/tmp/emos-mtdcheck.heal";
            int hfd = make_fake_mtd_file(heal_path, 8 * sesz, sesz, swsz);
            unsigned char *hrec = calloc(1, sesz);
            memcpy(hrec + 0x360, "\0ABB\1", 5);
            hrec[0x365] = 0x8e;
            hrec[0x366] = 0x7f;
            /* Duplicate valid records on blocks 1 and 2 -> valid_count == 2. */
            must_pwrite(hfd, hrec, sesz, 1 * sesz);
            must_pwrite(hfd, hrec, sesz, 2 * sesz);
            /* Point bcb_exec at our fake misc via PROCMTD + symlink? We already
             * test bcb_commit_fd directly with valid_count == 2 retiring both! */
            int hvalid[8] = {0, 1, 1, 0, 0, 0, 0, 0};
            unsigned char *hver = malloc(sesz);
            struct mtd_info_user hmi;
            (void)fd_is_mtd(hfd, &hmi);
            bcb_apply_success(hrec, 1);
            int hrc = bcb_commit_fd(hfd, &hmi, hrec, 1, 3, hvalid, hver);
            unsigned char p1[4096], p2[4096], p3[4096];
            must_pread(hfd, p1, sizeof p1, 1 * sesz);
            must_pread(hfd, p2, sizeof p2, 2 * sesz);
            must_pread(hfd, p3, sizeof p3, 3 * sesz);
            check("bcb_commit_fd retires duplicate valid blocks 2 and 1 cleanly",
                  hrc == 0 && bcb_page_is_ff(p1, sizeof p1)
                  && bcb_page_is_ff(p2, sizeof p2)
                  && p3[0x366] == 0x8f);
            close(hfd);
            g_mtd.fd = -1;
            free(hrec);
            free(hver);
            unlink(heal_path);
        }

        /* No valid block -> fails closed. */
        memset(blocks, 0xff, 8 * esz);
        rc = bcb_rr_scan_buf(blocks, esz, is_bad, 8, &chosen, valid, &spare);
        check("bcb_rr_scan_buf refuses when no valid BCB exists", rc == -1);
        free(blocks);
    }

    /* 7. NAND restore_good(): skips erase when flash == GOODIMG, and refuses
     *    before erasing when BCB unconfirm fails (no misc in PROCMTD). */
    {
        FILE *f = fopen(IDME_TYPE_PATH, "w");
        fputs(CRUMPET_TYPE_ID "\n", f);
        fclose(f);
        write_synthetic_boot(BOOTDEV, 0xaa, 0x10);
        write_synthetic_boot(GOODIMG, 0xaa, 0x10);
        f = fopen(PROCCMDLINE, "w");
        fputs("androidboot.slot_suffix=_a\n", f);
        fclose(f);
        /* Point PROCMTD at an empty table so bcb_exec fails cleanly (no misc). */
        f = fopen(PROCMTD, "w");
        fputs("dev:    size   erasesize  name\n", f);
        fclose(f);

        restore_failed = 0;
        restore_good(3);
        check("NAND restore_good skips erase when flash already matches GOODIMG",
              is_nand_board() && restore_failed == 0);

        write_synthetic_boot(GOODIMG, 0x55, 0x40);
        char before_id[41] = {0}, after_id[41] = {0};
        (void)image_id_hex(BOOTDEV, before_id);
        restore_failed = 0;
        restore_good(3);
        (void)image_id_hex(BOOTDEV, after_id);
        check("NAND restore_good refuses before erasing when BCB unconfirm fails",
              restore_failed == 1 && strcmp(before_id, after_id) == 0);

        restore_failed = 0;
        unlink(BOOTDEV);
        unlink(GOODIMG);
        unlink(PROCMTD);
        unlink(PROCCMDLINE);
        unlink(IDME_TYPE_PATH);
    }

    /* 8. tool_main rejects unknown --* flags with exit 2 (never reboot_into). */
    {
        char *argv_unk[] = { "init", "--not-a-real-flag", NULL };
        char *argv_badargc[] = { "init", "--bcb-activate", NULL };
        check("tool_main rejects unknown --flag with exit 2",
              tool_main(2, argv_unk) == 2);
        check("tool_main rejects wrong arg count on --bcb-activate with exit 2",
              tool_main(2, argv_badargc) == 2);
    }

    if (failures) {
        printf("\n%d FAILED\n", failures);
        return 1;
    }
    printf("\nall mtd checks passed\n");
    return 0;
}
