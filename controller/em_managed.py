"""Home Assistant catalogs and expiring, reference-only indicator leases."""
import json
from pathlib import Path
import re
import time

from em_notification import CHIMES, PRIORITY_STYLES

LEASE = 120
TOKEN = re.compile("[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,95}")
DOT = re.compile("[0-9a-f]{12}")


def validate_group(key, row):
    required = {"label", "dots"}
    optional = {"color", "motion", "period", "sound", "volume", "frequency"}
    if (not TOKEN.fullmatch(key) or not isinstance(row, dict)
            or not required <= row.keys() <= required | optional):
        raise ValueError("Invalid profile")
    dots = row["dots"]
    if (not isinstance(row["label"], str) or not 1 <= len(row["label"]) <= 100
            or not isinstance(dots, list) or not 1 <= len(dots) <= 128
            or (dots != ["*"] and not all(isinstance(d, str) and DOT.fullmatch(d) for d in dots))):
        raise ValueError("Invalid target")
    if "color" in row:
        rgb = row["color"]
        if not (isinstance(rgb, list) and len(rgb) == 3 and any(rgb)
                and all(type(n) is int and 0 <= n <= 255 for n in rgb)):
            raise ValueError("Invalid color")
    if row.get("motion", "pulse") not in ("pulse", "flash", "spin", "rotate", "solid"):
        raise ValueError("Invalid motion")
    if row.get("sound", "Silent") not in CHIMES:
        raise ValueError("Unknown sound")
    for field, low, high in (("volume", 0, 100), ("frequency", 1, 12), ("period", 400, 10000)):
        if field in row and (type(row[field]) is not int or not low <= row[field] <= high):
            raise ValueError("Invalid " + field)


class Source:
    def __init__(self, root, owner):
        self.owner = owner
        self.path = root / (owner + ".json")
        data = json.loads(self.path.read_text()) if self.path.exists() else {}
        self.groups = data.get("groups", {})
        self.disabled = set(data.get("disabled", []))
        self.cleared = set(data.get("cleared", []))
        self.requests = {}
        self.until = 0

    def save(self):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(dict(groups=self.groups, disabled=sorted(self.disabled),
                                       cleared=sorted(self.cleared))))
        tmp.replace(self.path)

    def apply(self, action, rows):
        if not isinstance(rows, dict) or len(rows) > 512:
            raise ValueError("Invalid notification set")
        if action == "profiles":
            for key, row in rows.items():
                validate_group(key, row)
            changed = rows != self.groups
            self.groups = rows
            self.disabled.intersection_update(rows)
            self.requests = {k: v for k, v in self.requests.items() if v.split("/")[0] in rows}
        elif action == "active":
            for key, ref in rows.items():
                if not TOKEN.fullmatch(key) or not isinstance(ref, str):
                    raise ValueError("Invalid activation")
                group, level = ref.split("/")
                if group not in self.groups or level not in PRIORITY_STYLES:
                    raise ValueError("Unknown profile")
            changed = self.cleared - rows.keys()
            self.cleared.intersection_update(rows)
            self.requests = rows
            self.until = time.time() + LEASE
        else:
            raise ValueError("Unknown operation")
        if changed:
            self.save()

    def visible(self):
        if self.until <= time.time():
            return
        for key, ref in self.requests.items():
            group, level = ref.split("/")
            if key not in self.cleared and group not in self.disabled:
                yield key, group, level

    def snapshot(self, prefs):
        targets = {}
        for _, group, level in self.visible():
            row = self.groups[group]
            if PRIORITY_STYLES[level] not in prefs.available():
                continue
            item = (level, tuple(row.get("color", [])), self.owner + ":" + group)
            for target in row["dots"]:
                if item not in targets.setdefault(target, []):
                    targets[target].append(item)
        return targets

    def control(self, action, key):
        if action == "clear" and key in self.requests:
            self.cleared.add(key)
        elif action in ("disable", "enable") and key in self.groups:
            if action == "disable":
                self.disabled.add(key)
            else:
                self.disabled.discard(key)
        else:
            raise ValueError("Unknown managed indicator")
        self.save()

OWNER = re.compile("[a-z][a-z0-9_-]{0,47}")


class Managed:
    """HA supplies a logical source name to separate catalogs and renewal timers."""

    def __init__(self, root=Path("data")):
        self.root = root / "notification-sources"
        self.sources = {p.stem: Source(self.root, p.stem) for p in self.root.glob("*.json")
                        if OWNER.fullmatch(p.stem)}

    def receive(self, owner, action, payload):
        if not OWNER.fullmatch(owner) or len(payload) > 65536:
            raise ValueError("Invalid source or oversized request")
        rows = json.loads(payload)
        source = self.sources.get(owner)
        if source is None:
            if rows == {} and action in ("profiles", "active"):
                return Source(self.root, owner)
            if action != "profiles" or not rows or len(self.sources) >= 128:
                raise ValueError("Register a profile first")
            self.root.mkdir(mode=0o700, parents=True, exist_ok=True)
            source = Source(self.root, owner)
        source.apply(action, rows)
        if source.groups:
            self.sources[owner] = source
        else:
            source.path.unlink(missing_ok=True)
            self.sources.pop(owner, None)
        return source

    @property
    def groups(self):
        return {owner + ":" + key: row for owner, source in self.sources.items()
                for key, row in source.groups.items()}

    def control(self, action, key):
        owner, local = key.split(":", 1)
        self.sources[owner].control(action, local)

    def snapshot(self, prefs):
        targets = {}
        for source in self.sources.values():
            for dot, items in source.snapshot(prefs).items():
                targets.setdefault(dot, []).extend(items)
        return targets

    def next_deadline(self):
        now = time.time()
        return min((s.until for s in self.sources.values() if s.requests and s.until > now), default=now)
