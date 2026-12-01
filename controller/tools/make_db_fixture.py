"""
Write the database a released controller creates, as SQL, for
tests/test_released_databases.py.

    python controller/tools/make_db_fixture.py controller-v2.27.2

It must be the RELEASED code that builds it. The migrations seed the fleet
settings from DEFAULT_DEVICE_CONFIG, so replaying the first N of today's
migrations gives an "old" database holding today's defaults, and an upgrade
no user has ever made. Holds one fake Echo, no users and no credentials.
Add one per GA, and one per EA whose schema or defaults changed.
"""

import io
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "controller/tests/fixtures/db"

BUILD = """
import sqlite3, sys
sys.path.insert(0, sys.argv[1])
import em_db
em_db.init(sys.argv[2])
em_db.register_new_device("fixture-echo", "192.0.2.20", "v0.0.0")
em_db.approve_device("fixture-echo", "Fixture")
con = sqlite3.connect(sys.argv[2])
sys.stdout.write("\\n".join(con.iterdump()) + "\\n")
"""


def main(tag: str) -> None:
    tar = subprocess.run(["git", "archive", tag, "controller"], cwd=ROOT,
                         check=True, capture_output=True).stdout
    with tempfile.TemporaryDirectory() as tmp:
        with tarfile.open(fileobj=io.BytesIO(tar)) as t:
            t.extractall(tmp, filter="data")
        sql = subprocess.run(
            [sys.executable, "-c", BUILD, f"{tmp}/controller", f"{tmp}/em.db"],
            cwd=tmp, check=True, capture_output=True, text=True).stdout
    OUT.mkdir(parents=True, exist_ok=True)
    (OUT / f"{tag}.sql").write_text(sql)
    print(f"{tag}: {len(sql)} bytes")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
