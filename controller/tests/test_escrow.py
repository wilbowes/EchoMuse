"""em_escrow: which Echo each escrowed boot image belongs to (#1345).

A restore from a file asks the controller whose image it is. Two Dots of one
model on one FireOS build escrow byte-identical images, so the verdict is by
content and serial, never by file name.
"""
import asyncio
import json

import pytest

import em_escrow as esc

A, B, C = "G09099990000AB12", "G09099990000CD34", "G09099990000EF56"
M1, M2, M3 = "a" * 32, "b" * 32, "c" * 32


def test_match_foreign_and_no_record(tmp_path):
    p = tmp_path / esc.RECORDS_FILE
    esc.record(p, A, M1, 16 << 20, "stock")
    assert esc.check(p, A, M1) == {"verdict": "match", "owner": "AB12"}
    assert esc.check(p, A, M2) == {"verdict": "foreign", "owner": None}
    # B never escrowed here: no record, and A's copy is named so the
    # wizard can say so.
    assert esc.check(p, B, M1) == {"verdict": "no_record", "owner": "AB12"}
    esc.record(p, B, M2, 16 << 20, "stock")
    assert esc.check(p, A, M2) == {"verdict": "foreign", "owner": "CD34"}


def test_identical_twins_both_match(tmp_path):
    """The #1345 report: same model, same build, same bytes, both Echoes."""
    p = tmp_path / esc.RECORDS_FILE
    esc.record(p, A, M1, 1, "stock")
    esc.record(p, B, M1, 1, "stock")
    assert esc.check(p, A, M1)["verdict"] == "match"
    assert esc.check(p, B, M1)["verdict"] == "match"


def test_every_run_kept_up_to_the_cap(tmp_path):
    """A re-run escrows again (a stock read, then an emOS one); an earlier
    run's file stays this Echo's own."""
    p = tmp_path / esc.RECORDS_FILE
    md5s = [f"{i:032x}" for i in range(esc.KEEP_PER_SERIAL + 2)]
    for i, m in enumerate(md5s):
        esc.record(p, A, m, 1, "stock", now=i)
    assert esc.check(p, A, md5s[0])["verdict"] == "foreign"  # aged out
    assert all(esc.check(p, A, m)["verdict"] == "match" for m in md5s[2:])
    esc.record(p, A, md5s[2], 1, "stock", now=99)  # a repeat moves to newest
    rows = json.loads(p.read_text())[A]
    assert len(rows) == esc.KEEP_PER_SERIAL and rows[-1]["md5"] == md5s[2]


def test_unreadable_serial_and_missing_or_corrupt_store(tmp_path):
    p = tmp_path / esc.RECORDS_FILE
    assert esc.check(p, None, M1) == {"verdict": "no_record", "owner": None}
    p.write_text("{not json")
    assert esc.check(p, A, M1)["verdict"] == "no_record"
    esc.record(p, A, M1, 1, "before-patch")  # a corrupt store is replaced
    assert esc.check(p, A, M1.upper())["verdict"] == "match"


@pytest.mark.parametrize("serial,md5,size,kind", [
    ("", M1, 1, "stock"), ("../etc", M1, 1, "stock"), (A, "xyz", 1, "stock"),
    (A, M1, 0, "stock"), (A, M1, True, "stock"), (A, M1, "1", "stock"), (A, M1, 1, "emos-ish"),
])
def test_record_refuses_malformed(tmp_path, serial, md5, size, kind):
    with pytest.raises(ValueError):
        esc.record(tmp_path / esc.RECORDS_FILE, serial, md5, size, kind)
    assert not (tmp_path / esc.RECORDS_FILE).exists()


def test_routes_record_then_check(tmp_path, monkeypatch):
    from aiohttp import web
    from aiohttp.test_utils import TestClient, TestServer

    import em_routes_provision as rp

    monkeypatch.setenv("DB_PATH", str(tmp_path / "echomuse.db"))

    async def run():
        app = web.Application()
        app.router.add_post("/rec", rp._post_provision_escrow_record.__wrapped__)
        app.router.add_post("/chk", rp._post_provision_escrow_check.__wrapped__)
        async with TestClient(TestServer(app)) as c:
            ok = await c.post("/rec", json={"serial": A, "md5": M1, "size": 5, "kind": "stock"})
            bad = await c.post("/rec", json={"serial": A, "md5": "nope", "size": 5, "kind": "stock"})
            arr = await c.post("/chk", json=[A, M1])
            mine = await (await c.post("/chk", json={"serial": A, "md5": M1})).json()
            other = await (await c.post("/chk", json={"serial": C, "md5": M1})).json()
            return ok.status, bad.status, arr.status, mine, other

    ok, bad, arr, mine, other = asyncio.run(run())
    assert (ok, bad, arr) == (200, 400, 400)
    assert mine == {"verdict": "match", "owner": "AB12"}
    assert other == {"verdict": "no_record", "owner": "AB12"}
    assert (tmp_path / esc.RECORDS_FILE).is_file()


def test_routes_are_admin_only():
    import em_routes_provision as rp
    for h in (rp._post_provision_escrow_record, rp._post_provision_escrow_check):
        assert hasattr(h, "__wrapped__"), f"{h.__name__} is not behind require_admin"
