"""Managed leases have a narrower contract than profile registration."""
import json
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

from em_managed import Managed, Source
from em_notification import Preferences


class ManagedTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.prefs = Preferences(self.root / "settings.json")
        self.m = Source(self.root, "example")
        self.mac = "02ec12345678"
        self.group = "a" * 32
        self.first, self.second = "b" * 32, "c" * 32
        self.profiles = {self.group: {"label": "Example", "dots": [self.mac], "color": [1, 2, 3]}}
        self.rows = {key: self.group + "/medium" for key in (self.first, self.second)}
        self.send("profiles", self.profiles)

    def send(self, action, rows):
        self.m.apply(action, rows)

    def test_clearing_survives_renewal_and_restart(self):
        self.send("active", self.rows)
        self.assertEqual(len(self.m.snapshot(self.prefs)[self.mac]), 1)
        self.m.control("clear", self.first)
        self.m = Source(self.root, "example")
        self.assertFalse(self.m.requests)
        self.send("active", self.rows)
        self.assertEqual([item[0] for item in self.m.visible()], [self.second])
        self.m.control("clear", self.second)
        self.send("active", self.rows)
        self.assertFalse(self.m.snapshot(self.prefs))
        self.send("active", {})
        self.assertFalse(self.m.cleared)

    def test_disable_delete_and_expiry(self):
        self.send("active", self.rows)
        self.m.control("disable", self.group)
        self.send("active", self.rows)
        self.assertFalse(list(self.m.visible()))
        self.m.control("enable", self.group)
        self.assertEqual(len(list(self.m.visible())), 2)
        with patch("em_managed.time.time", return_value=self.m.until + 1):
            self.assertFalse(self.m.snapshot(self.prefs))
        self.send("profiles", {})
        self.assertFalse(self.m.requests)
        with self.assertRaises(ValueError):
            self.send("active", self.rows)

    def test_reject_free_form(self):
        self.send("active", self.rows)
        for invalid in ("other/medium", self.group + "/urgent", {"color": [5, 6, 7]}):
            with self.assertRaises(ValueError):
                self.send("active", {self.first: invalid})
        with self.assertRaises(ValueError):
            self.send("profiles", {self.group: dict(self.profiles[self.group], priority=999)})
        self.assertEqual(self.m.requests, self.rows)


class SourceTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.registry = Managed(self.root)
        self.prefs = Preferences(self.root / "settings.json")
        self.catalog = json.dumps({"ready": {"label": "Ready", "dots": ["*"]}})
        for source in ("washer", "security"):
            self.registry.receive(source, "profiles", self.catalog)
            self.renew(source)

    def renew(self, source):
        self.registry.receive(source, "active", '{"same":"ready/low"}')

    def test_separate_sources_and_restart(self):
        self.assertEqual(len(self.registry.snapshot(self.prefs)["*"]), 2)
        self.registry.receive("washer", "profiles", self.catalog.replace("Ready", "Changed"))
        self.assertEqual(self.registry.groups["security:ready"]["label"], "Ready")
        self.registry.receive("washer", "active", "{}")
        self.assertEqual(self.registry.snapshot(self.prefs)["*"], [("low", (), "security:ready")])
        self.registry.receive("washer", "profiles", "{}")
        self.assertEqual(list(self.registry.groups), ["security:ready"])
        self.registry.control("clear", "security:same")
        self.registry = Managed(self.root)
        self.renew("security")
        self.assertFalse(self.registry.snapshot(self.prefs))

    def test_reject_invalid_source_and_unknown_profile(self):
        for name in ("../bad", "", "bad:source"):
            with self.assertRaises(ValueError):
                self.registry.receive(name, "profiles", self.catalog)
        with self.assertRaises(ValueError):
            self.renew("new")
        with self.assertRaises(ValueError):
            self.registry.receive("new", "profiles", '{"bad":{"color":[1,2,3]}}')
        self.assertNotIn("new", self.registry.sources)

    def test_expiry_and_disable_are_independent(self):
        self.registry.sources["washer"].until = time.time() - 1
        self.renew("security")
        self.assertEqual(self.registry.snapshot(self.prefs)["*"], [("low", (), "security:ready")])
        self.registry.control("disable", "security:ready")
        self.renew("washer")
        self.assertEqual(self.registry.snapshot(self.prefs)["*"], [("low", (), "washer:ready")])
