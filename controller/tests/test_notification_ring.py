import asyncio
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import em_notification as notification

from em_notification import PRESETS, Ring


class NotificationTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.prefs = notification.Preferences(self.root / "settings.json")
        # Exercise upgrades from the original saved notification library.
        self.prefs.data = self.prefs.validate(dict(self.prefs.data, style=notification.INFO, deleted=[]))
        self.enterContext(patch.object(notification, "preferences", self.prefs))
        self.server = SimpleNamespace(device_id="office", mic_muted=False)
        self.send = AsyncMock()
        self.device = SimpleNamespace(led_anim_capable=True, timer_alarm_ringing=False,
                                      is_busy=lambda: False, control_ws=SimpleNamespace(send=self.send))
        self.ring = Ring(self.server, {"office": self.device})

    async def test_private_indicators(self):
        self.server.mac_address = "02:EC:00:00:00:01"
        self.ring.groups = {"a": {}, "b": {}}
        first = ("medium", (0,255,255), "a")
        second = ("medium", (80,0,255), "b")
        snapshot = {"*":[first], "02ec00000001":[second]}
        self.ring.set_private(snapshot)
        start = self.ring.private_start
        data = self.prefs.data
        self.assertEqual(self.ring.private_choice(start, data, notification.INFO), first)
        self.assertEqual(self.ring.private_choice(start+4, data, notification.INFO), second)
        self.ring.set_broadcast(True, style=notification.INFO, announce=False)
        self.assertIsNone(self.ring.private_choice(start+8, data, notification.INFO))
        self.ring.set_broadcast(True, style=notification.CRITICAL, announce=False)
        self.assertIsNone(self.ring.private_choice(start, data, notification.CRITICAL))
        self.ring.set_broadcast(False)
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["colors"], [[0,255,255]])
        self.ring.set_private({"02ec00000002":[(0,255,255)]})
        await asyncio.wait_for(self.ring.task, 2)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "off")

    async def test_managed_priority_colors_and_fallback(self):
        self.server.mac_address = "02:EC:00:00:00:01"
        self.server.output_mute = SimpleNamespace(muted=False)
        self.device.speaker_busy = 0
        self.device.cancel_event = asyncio.Event()
        data = self.prefs.data
        data["audible"] = True
        levels = notification.PRIORITY_STYLES
        self.assertEqual([self.prefs.label(k).lower() for k in levels.values()], list(levels))
        self.ring.groups = {"recipient": {}}

        def snapshot(*priorities):
            return {"*": [(level, (0, 17, 255), "recipient") for level in priorities]}
        play = AsyncMock()
        with patch.object(notification, "play_pcm", play), patch.object(self.ring, "kick"):
            self.ring.set_private(snapshot("low", "high"))
            await self.ring.refresh()
            play.assert_awaited_once_with(self.device, notification.CHIME_AUDIO["Warning double"])
            self.assertEqual(self.device.notification_frame[0][1], levels["high"])
            self.assertEqual(self.device.notification_frame[0][4], [[0, 17, 255]])
            self.ring.set_private(snapshot("low", "high"))
            await self.ring.refresh()
            play.assert_awaited_once()
            profile = data["phases"][levels["high"]]
            profile.update(overrideRecipientColor=True,
                           arrivalRing=dict(pattern="pulse", colors=[[1, 2, 3]], periodMs=1200),
                           pendingRing=dict(pattern="flash", colors=[[4, 5, 6]], periodMs=1100))
            await self.ring.refresh()
            self.assertEqual(self.device.notification_frame[0][4], [[1, 2, 3]])
            self.ring.private_until = 0
            await self.ring.refresh()
            self.assertEqual(self.device.notification_frame[0][3:], ("flash", [[4, 5, 6]], 1100))
            self.ring.set_private(snapshot("low"))
            await self.ring.refresh()
            self.assertEqual(self.device.notification_frame[0][:2], ("pending", levels["low"]))
            play.assert_awaited_once()
            self.ring.set_private({})
            await self.ring.refresh()
            self.assertIsNone(self.device.notification_frame[0])
            self.prefs.save(data)
            self.prefs.load()
            self.assertTrue(self.prefs.data["phases"][levels["high"]]["overrideRecipientColor"])
            self.assertFalse(self.prefs.data["phases"][levels["medium"]]["overrideRecipientColor"])

    async def test_presets_and_clear(self):
        self.assertEqual(self.prefs.data["style"], "Yellow slow pulse")
        self.ring.enabled = True
        for style, (pattern, colors, period) in PRESETS.items():
            self.prefs.data["style"] = style
            await self.ring.refresh()
            anim = json.loads(self.send.call_args.args[0])["anim"]
            if pattern == "flash":
                self.assertEqual(anim, dict(pattern="pulse", colors=colors, periodMs=period, ttlSec=25))
                continue
            if style == notification.PRIORITY_STYLES["minimum"]:
                colors = [[0, 10, 54]]
            self.assertEqual((anim["pattern"], anim["colors"], anim["periodMs"]),
                             (pattern, colors, period))
        self.ring.enabled = False
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"], {"pattern": "off"})

    async def test_critical_flash_and_mute(self):
        from em_notification import CRITICAL, Preferences
        self.assertNotIn("Red steady", PRESETS)
        self.assertEqual(Preferences.validate(dict(enabled=True, style="Red steady", custom={}))["style"], CRITICAL)
        with self.assertRaisesRegex(ValueError, "reserved"):
            Preferences.validate(dict(enabled=True, style="S", custom={"S":dict(pattern="solid",colors=[[255,0,0]])}))
        self.ring.enabled = True
        self.prefs.data["style"] = CRITICAL
        self.ring.arm_cue()
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"],
                         dict(pattern="pulse", colors=[[180, 0, 0]], periodMs=1000, ttlSec=25))
        self.ring.arrival_until = 0
        await self.ring.refresh()
        self.send.assert_awaited_once()
        self.device.notification_frame = (self.device.notification_frame[0], 0)
        await self.ring.refresh()
        self.assertEqual(self.send.await_count, 2)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "pulse")
        self.server.mic_muted = True
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "off")

    async def test_resume_and_ownership(self):
        self.ring.enabled = True
        self.device.timer_alarm_ringing = True
        await self.ring.refresh()
        self.send.assert_not_called()
        self.device.timer_alarm_ringing = False
        await self.ring.refresh()
        await self.ring.refresh()
        self.send.assert_awaited_once()
        self.device.notification_frame = (None, 0)
        self.ring.enabled = False
        await self.ring.refresh()
        self.send.assert_awaited_once()

    async def test_shared_selection_survives_restart(self):
        other = Ring(self.server, {"office": self.device})
        self.prefs.save(dict(self.prefs.data, style="Category · Success"))
        restored = notification.Preferences(self.prefs.path)
        restored.load()
        with patch.object(notification, "preferences", restored):
            for ring in (self.ring, other):
                ring.enabled = True
                await ring.refresh()
                self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["colors"],
                                 PRESETS["Category · Success"][1])
        self.assertEqual(list(self.root.iterdir()), [self.prefs.path])

    async def test_broadcast_preserves_local_intent(self):
        self.ring.set_broadcast(True)
        await self.ring.refresh()
        self.assertFalse(self.ring.enabled)
        self.send.assert_awaited_once()
        self.prefs.data["style"] = "Category · Success"
        self.ring.configure(True)
        self.ring.set_broadcast(False)
        await self.ring.refresh()
        self.assertTrue(self.ring.enabled)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["colors"],
                         PRESETS["Category · Success"][1])
        self.ring.configure(False)
        await asyncio.wait_for(self.ring.task, 2)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "off")


    async def test_audio_once_per_activation(self):
        import em_notification as n
        from unittest.mock import patch
        self.server.output_mute = SimpleNamespace(muted=False)
        self.device.speaker_busy = 0
        self.device.cancel_event = asyncio.Event()
        play = AsyncMock()
        with patch.dict(n.preferences.data, audible=True), patch.object(n, "play_pcm", play):
            self.ring.set_broadcast(True)
            await asyncio.sleep(.1)
            self.device.notification_frame = (None, 0)
            await self.ring.refresh()
            play.assert_awaited_once()
            self.assertEqual(len(play.await_args.args[1]), 138240)
            self.ring.set_broadcast(False)
            await self.ring.task
            self.server.output_mute.muted = True
            self.ring.configure(True)
            await asyncio.sleep(.1)
            self.ring.configure(False)
            await self.ring.task
            play.assert_awaited_once()

    async def test_arrival_pending_repeat_and_clear(self):
        import em_notification as n
        from unittest.mock import patch
        self.server.output_mute = SimpleNamespace(muted=False)
        self.device.speaker_busy = 0
        self.device.cancel_event = asyncio.Event()
        play = AsyncMock()
        with patch.dict(n.preferences.data, audible=True), patch.object(n, "play_pcm", play):
            self.ring.enabled = True
            self.ring.arm_cue()
            await self.ring.refresh()
            self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "solid")
            play.assert_awaited_once_with(self.device, n.CHIME_AUDIO["Echo 01 · Classic"])
            self.ring.arrival_until = 0
            await self.ring.refresh()
            self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "pulse")
            self.assertEqual(play.await_count, 1)
            for expected in (2, 3):
                self.ring.next_cue = asyncio.get_running_loop().time() - .01
                await self.ring.refresh()
                self.assertEqual(play.await_count, expected)
                self.assertTrue(185000 < len(play.await_args.args[1]) <= 192000)
                await self.ring.refresh()
                self.assertEqual(play.await_count, expected)
            self.ring.enabled = False
            self.ring.next_cue = 0
            await self.ring.refresh()
            self.assertEqual(play.await_count, 3)
            self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "off")

    async def test_pending_multiplier_survives_renewal(self):
        profile = self.prefs.data["phases"][notification.INFO]
        profile["soundMultiplier"] = 5
        self.prefs.save(self.prefs.data)
        self.prefs.load()
        self.ring.enabled = True
        await self.ring.refresh()
        due = asyncio.get_running_loop().time() - .01
        self.ring.next_cue = due
        await self.ring.refresh()
        self.assertAlmostEqual(self.ring.next_cue, due + 20)
        self.device.notification_frame = (self.device.notification_frame[0], 0)
        await self.ring.refresh()
        self.assertAlmostEqual(self.ring.next_cue, due + 20)
        for bad in (0, 13, 1.5, True):
            self.prefs.data["phases"][notification.INFO]["soundMultiplier"] = bad
            with self.assertRaisesRegex(ValueError, "frequency"):
                self.prefs.validate(self.prefs.data)

    def test_pending_intervals(self):
        timing = notification.pending_timing
        alarm = {"pendingSound": "Alarm"}
        self.assertEqual(timing("flash", 1000, alarm), (1, 4))
        self.assertEqual(timing("pulse", 400, alarm), (.4, 1.6))
        alarm["soundMultiplier"] = 3
        self.assertEqual(timing("spin", 100, alarm), (1.2, 3.6))
        self.assertEqual(timing("solid", 0, alarm), (4, 12))
        self.assertEqual(timing("flash", 1200, alarm), (1.2, 3.6))

    async def test_single_dot_isolation_and_preemption(self):
        import em_notification as n
        self.device.speaker_busy = 0
        self.server.output_mute = SimpleNamespace(muted=False)
        self.device.cancel_event = asyncio.Event()
        other = AsyncMock()
        self.ring.devices["other"] = SimpleNamespace(control_ws=SimpleNamespace(send=other))
        original = json.dumps(n.preferences.data)
        token = self.ring.start_test(n.CRITICAL, False)
        await asyncio.sleep(.02)
        self.assertFalse(self.ring.enabled or self.ring.broadcast)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["colors"], [[180,0,0]])
        self.assertFalse(self.ring.stop_test("stale"))
        with self.assertRaises(ValueError):
            self.ring.start_test("Category · Success", False)
        self.ring.set_broadcast(True)
        self.assertFalse(self.ring.stop_test(token))
        self.assertTrue(self.ring.broadcast)
        self.ring.set_broadcast(False)
        await asyncio.wait_for(self.ring.task, 1)
        other.assert_not_called()
        self.assertEqual(original, json.dumps(n.preferences.data))
        self.assertFalse(self.prefs.path.exists())

    async def test_dot_draft_and_stop(self):
        self.device.speaker_busy = 0
        self.server.output_mute = SimpleNamespace(muted=False)
        draft = dict(custom={"New":dict(pattern="pulse", colors=[[40,50,60]],periodMs=1200)})
        token = self.ring.start_test("New", False, draft)
        await asyncio.sleep(.02)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["colors"], [[40,50,60]])
        self.assertTrue(self.ring.stop_test(token))
        await asyncio.wait_for(self.ring.task, 1)
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], "off")
        self.assertEqual(self.prefs.data["style"], "Yellow slow pulse")
        self.server.mic_muted = True
        with self.assertRaises(ValueError):
            self.ring.start_test("Category · Success", False)

    async def test_individual_preview_phases(self):
        self.device.speaker_busy = 0
        for phase, pattern, duration in [("arrival","solid",1.5), ("pending","pulse",15)]:
            token = self.ring.start_test("Yellow slow pulse", False, phase=phase)
            await asyncio.sleep(.02)
            self.assertEqual(self.ring.test_duration, duration)
            self.assertEqual(json.loads(self.send.call_args.args[0])["anim"]["pattern"], pattern)
            self.ring.stop_test(token)
            await asyncio.wait_for(self.ring.task, 1)
        with self.assertRaises(ValueError):
            self.ring.start_test("Yellow slow pulse", False, phase="invalid")

    def test_swell_tracks_ring(self):
        import em_notification as n
        from array import array
        for period in (400, 1800, 4000, 10000):
            samples = array("h", n.pulse_pcm(period, 10))
            self.assertEqual(len(samples), 24 * period)
            self.assertEqual((samples[0], samples[-1]), (0, 0))
            size = len(samples) // 10
            peaks = [max(samples[i*size:(i+1)*size]) for i in range(10)]
            self.assertLess(peaks[0], 40)
            self.assertGreater(peaks[4], 350)
            self.assertEqual(peaks[:5], sorted(peaks[:5]))
            self.assertEqual(peaks[5:], sorted(peaks[5:], reverse=True))

    async def test_independent_phase_rings(self):
        from em_notification import Preferences
        prefs = Preferences()
        prefs.data = prefs.validate(dict(prefs.data, style=notification.INFO, deleted=[]))
        key = "Yellow slow pulse"
        phase = dict(arrivalRing=dict(pattern="spin", colors=[[20,80,160],[10,20,30]],periodMs=90),
                     pendingRing=dict(pattern="pulse", colors=[[60,180,100]],periodMs=2700),
                     arrivalBrightness=50, pendingBrightness=25, arrivalLevel=32, level=9)
        prefs.data = prefs.validate(dict(prefs.data, phases={key:phase}))
        self.ring.test_config = prefs
        self.ring.arm_cue()
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"],
                         dict(pattern="spin",colors=[[10,40,80],[5,10,15]],periodMs=90,ttlSec=25))
        self.ring.arrival_until = 0
        await self.ring.refresh()
        self.assertEqual(json.loads(self.send.call_args.args[0])["anim"],
                         dict(pattern="pulse",colors=[[15,45,25]],periodMs=2700,ttlSec=25))
        self.assertEqual(prefs.validate(prefs.data), prefs.data)
        phase["arrivalRing"] = dict(pattern="solid", colors=[[255,0,0]],periodMs=0)
        with self.assertRaisesRegex(ValueError, "reserved"):
            prefs.validate(dict(prefs.data, phases={key:phase}))

    async def test_chime_library(self):
        import em_notification as n
        self.assertEqual(set(n.DEFAULT_CHIMES), set(n.PRESETS))
        self.assertEqual(len(set(n.chime_pcm(k) for k in n.CHIMES)), len(n.CHIMES))
        self.assertEqual(n.chime_pcm("Silent"), b"")


class NotificationPreferencesTests(unittest.TestCase):
    def test_initial_categories_and_legacy_selection(self):
        with tempfile.TemporaryDirectory() as folder:
            prefs = notification.Preferences(Path(folder) / "settings.json")
            self.assertEqual(set(prefs.options()), {
                "Critical",
                "High", "Medium", "Low", "Minimum"})
            self.assertEqual(prefs.data["style"], notification.PRIORITY_STYLES["medium"])
            prefs.save(prefs.restore_pattern("Purple pulse"))
            prefs.save(dict(prefs.data, style="Purple pulse"))
            prefs.load()
            self.assertEqual(prefs.data["style"], "Purple pulse")
            self.assertIn("Purple pulse", prefs.options())

    def test_saved_styles_and_validation(self):
        from em_notification import Preferences
        with tempfile.TemporaryDirectory() as folder:
            prefs = Preferences(Path(folder) / "test.json")
            spec = dict(pattern="pulse", colors=[[80, 55, 0]], periodMs=1600)
            data = dict(enabled=False, style="Amber", custom={"Amber": spec})
            prefs.save(data)
            restored = Preferences(prefs.path)
            restored.load()
            self.assertIn("Amber", restored.options())
            self.assertEqual(restored.animation(), ("pulse", [[80, 55, 0]], 1600))
            self.assertFalse(restored.data["enabled"])
            for bad in [dict(periodMs=1), dict(colors=[[999,0,0]]), dict(pattern="script")]:
                with self.assertRaises(ValueError):
                    prefs.save(dict(data, custom={"Amber": dict(spec, **bad)}))
            self.assertEqual(prefs.data, restored.data)

    def test_rename_override_reload_reset(self):
        from em_notification import Preferences, scaled_chime
        with tempfile.TemporaryDirectory() as folder:
            prefs = Preferences(Path(folder) / "settings.json")
            prefs.data = prefs.validate(dict(prefs.data, style=notification.INFO, deleted=[]))
            key = "Yellow slow pulse"
            spec = dict(pattern="pulse", colors=[[25,120,45]], periodMs=2000)
            prefs.save(dict(prefs.data, labels={key:"Front door"}, overrides={key:spec},
                            phases={key:dict(arrivalLevel=37,level=18,brightness=62)},
                            custom={"Desk":spec}))
            restored = Preferences(prefs.path)
            restored.load()
            self.assertEqual(restored.resolve("Front door"), key)
            self.assertIn("Front door", restored.options(True))
            self.assertEqual(restored.animation(), ("pulse", [[25,120,45]], 2000))
            self.assertEqual(restored.data["phases"][key]["arrivalLevel"],37)
            self.assertEqual(restored.data["phases"][key]["level"],18)
            self.assertEqual(restored.data["phases"][key]["brightness"],62)
            for bad in ("", "Desk", "Category · Success", "Red steady"):
                with self.assertRaises(ValueError):
                    restored.save(dict(restored.data, labels={key:bad}))
            restored.save(dict(restored.data,labels={"Desk":"Mailbox"},overrides={},phases={}))
            self.assertEqual(restored.animation(), PRESETS[key])
            self.assertEqual(restored.resolve("Mailbox"),"Desk")
            self.assertEqual(restored.data["phases"][key]["arrivalLevel"],100)
            self.assertEqual(restored.data["phases"][key]["level"],1)
            self.assertEqual(scaled_chime("Silver bells",0),bytes(48000))

    def test_delete_restore_and_references(self):
        from em_notification import Preferences
        with tempfile.TemporaryDirectory() as folder:
            prefs = Preferences(Path(folder) / "test.json")
            prefs.data = prefs.validate(dict(prefs.data, style=notification.INFO, deleted=[]))
            key = "Yellow slow pulse"
            spec = dict(pattern="pulse", colors=[[25,120,45]], periodMs=2000)
            prefs.save(dict(prefs.data, custom={"Desk":spec},style="Desk",
                            phases={key:dict(pending="Desk")}))
            prefs.save(prefs.remove_pattern("Desk",key))
            self.assertEqual(prefs.data["style"],key)
            self.assertNotIn("Desk", prefs.data["custom"])
            self.assertEqual(prefs.data["phases"][key]["pendingRing"],spec)
            prefs.save(dict(prefs.data, labels={key:"Renamed"},overrides={key:spec}))
            prefs.save(prefs.remove_pattern(key,"Category · Success"))
            prefs.load()
            self.assertEqual(prefs.data["style"],"Category · Success")
            self.assertNotIn(key, prefs.options())
            self.assertIsNone(prefs.resolve("Renamed"))
            prefs.save(prefs.restore_pattern(key))
            self.assertIn("Info", prefs.options())
            self.assertEqual(prefs.animation(key),PRESETS[key])
            self.assertEqual(prefs.data["style"],"Category · Success")
            for name in list(prefs.available())[1:]:
                prefs.save(prefs.remove_pattern(name,key))
            with self.assertRaisesRegex(ValueError, "last one"):
                prefs.remove_pattern(key,key)

    def test_local_category_priorities_and_expiry(self):
        from em_notification import ActiveNotifications, Preferences, CRITICAL, INFO
        with tempfile.TemporaryDirectory() as folder:
            prefs = Preferences(Path(folder) / "settings.json")
            prefs.data = prefs.validate(dict(prefs.data, style=notification.INFO, deleted=[]))
            keys = [prefs.resolve(name) for name in
                    ("Critical", "Warning", "Attention", "Reminder", "Personal", "Info", "Success")]
            self.assertEqual([prefs.data["phases"][key]["priority"] for key in keys],
                             [100, 80, 60, 50, 40, 20, 10])
            self.assertEqual(prefs.data["phases"][INFO]["level"], 1)
            self.assertEqual(prefs.data["phases"][CRITICAL]["pendingSound"], "Alarm")
            active = ActiveNotifications(Path(folder) / "active.json")
            active.update({key: 50 if key == keys[2] else 0 for key in reversed(keys)})
            for key in keys:
                self.assertEqual(active.winner(prefs.data, False), key)
                active.update({k: v for k, v in active.requests.items() if k != key})
            active.update({INFO: 0, keys[2]: 50, CRITICAL: 0})
            restored = ActiveNotifications(active.path)
            restored.load(prefs.available(), 51)
            self.assertEqual(list(restored.requests), [INFO, CRITICAL])
            self.assertEqual(restored.winner(prefs.data, False), CRITICAL)
            restored.update({INFO: 0})
            self.assertEqual(restored.winner(prefs.data, False), INFO)
            restored.update({})
            self.assertIsNone(restored.winner(prefs.data, False))

    def test_category_settings_survive_edits_and_restart(self):
        from em_notification import Preferences, INFO
        with tempfile.TemporaryDirectory() as folder:
            prefs = Preferences(Path(folder) / "settings.json")
            prefs.data["phases"][INFO].update(priority=35, level=4, autoClear=30)
            prefs.save(prefs.data)
            prefs.load()
            profile = prefs.data["phases"][INFO]
            self.assertEqual((profile["priority"], profile["level"], profile["autoClear"]), (35, 4, 30))
            for invalid in (dict(priority=101), dict(priority=True), dict(autoClear=-1)):
                with self.assertRaises(ValueError):
                    prefs.save(dict(prefs.data, phases={INFO: invalid}))
