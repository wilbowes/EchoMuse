"""Controller-side ESPHome entities and managed notification actions."""
import asyncio
import logging
import time

import em_db as db
import em_managed
import em_notification
from esphome.satellite_server import SatelliteServerProtocol, serve, _HANDLED
from esphome.vendor import api_pb2

log = logging.getLogger("echomuse.notifications")
RING_KEY = 7
STYLE_KEY = 8
MANAGED_ACTIONS = {12: "profiles", 13: "active"}


class RejectProtocol(SatelliteServerProtocol):
    """
    Minimal protocol that immediately rejects a second inbound connection.

    Sends DisconnectResponse on first message received, then closes.
    This keeps the TCP handshake but refuses to proceed with the ESPHome
    protocol — HA's ESPHome integration will retry later.
    """

    def __init__(self) -> None:
        super().__init__(server_name="reject", log_name="esphome.reject")
        self._rejected = False

    def handle_message(self, msg):
        if not self._rejected:
            self._rejected = True
            log.debug("[esphome.reject] Sending DisconnectResponse to second claimant")
            yield api_pb2.DisconnectResponse()
            self.close()


ENABLE_KEY = 9


class ControllerProtocol(SatelliteServerProtocol):
    """A notification endpoint, with no microphone or voice pipeline."""

    def __init__(self, fleet):
        super().__init__(server_name="echomuse-controller", log_name="esphome.controller")
        self.fleet = fleet
        self._disconnected_hook = fleet.disconnected

    def handle_message(self, msg):
        if isinstance(msg, api_pb2.DeviceInfoRequest):
            yield api_pb2.DeviceInfoResponse(
                name=self.server_name, friendly_name="EchoMuse Controller",
                mac_address=self.fleet.mac, manufacturer="EchoMuse",
                model="Controller", project_name="EchoMuse.Controller",
                project_version=self.fleet.version)
        elif isinstance(msg, api_pb2.ListEntitiesRequest):
            yield api_pb2.ListEntitiesSwitchResponse(
                key=RING_KEY, object_id="notification_ring",
                name="Notification Ring", icon="mdi:bell-ring")
            yield api_pb2.ListEntitiesSwitchResponse(
                key=ENABLE_KEY, object_id="notifications_enabled",
                name="Notifications Enabled", icon="mdi:bell-check")
            yield api_pb2.ListEntitiesSelectResponse(
                key=STYLE_KEY, object_id="notification_pattern",
                name="Notification Pattern", icon="mdi:palette",
                options=em_notification.preferences.options())
            for code, key in self.fleet.switches().items():
                name = em_notification.preferences.label(key)
                slug = em_notification.CATEGORIES[key][0].lower() if key in em_notification.CATEGORIES else f"{code:08x}"
                yield api_pb2.ListEntitiesSwitchResponse(
                    key=code, object_id="notification_" + slug,
                    name="Notification " + name, icon="mdi:bell-outline")
            for key, action in MANAGED_ACTIONS.items():
                yield api_pb2.ListEntitiesServicesResponse(
                    key=key, name="managed_" + action + "_" + self.fleet.mac.replace(":", "").lower(),
                    args=[api_pb2.ListEntitiesServicesArgument(name=field, type=api_pb2.SERVICE_ARG_TYPE_STRING)
                          for field in ("source", action)])
            yield api_pb2.ListEntitiesDoneResponse()
        elif isinstance(msg, api_pb2.ExecuteServiceRequest) and msg.key in MANAGED_ACTIONS:
            if len(msg.args) == 2:
                try:
                    source = self.fleet.managed.receive(
                        msg.args[0].string_, MANAGED_ACTIONS[msg.key], msg.args[1].string_)
                    self.fleet.refresh_managed()
                    log.info("Managed %s %s accepted (%d profiles, %d active)",
                             source.owner, MANAGED_ACTIONS[msg.key], len(source.groups), len(source.requests))
                except (ValueError, TypeError, RecursionError, OSError):
                    log.warning("Rejected invalid managed notification request")
            yield _HANDLED
        elif isinstance(msg, api_pb2.SubscribeStatesRequest):
            yield api_pb2.SwitchStateResponse(key=RING_KEY, state=self.fleet.enabled)
            yield from self.fleet.switch_states()
            yield from self.settings_states()
        elif isinstance(msg, api_pb2.SelectCommandRequest) and msg.key == STYLE_KEY:
            self.fleet.select(msg.state)
            yield from self.settings_states()
        elif isinstance(msg, api_pb2.SwitchCommandRequest) and msg.key == ENABLE_KEY:
            self.fleet.save(dict(em_notification.preferences.data, enabled=msg.state))
            yield from self.settings_states()
        elif isinstance(msg, api_pb2.SwitchCommandRequest) and msg.key == RING_KEY:
            self.fleet.set_enabled(msg.state)
            yield api_pb2.SwitchStateResponse(key=RING_KEY, state=self.fleet.enabled)
        elif isinstance(msg, api_pb2.SwitchCommandRequest) and msg.key in self.fleet.switches():
            key = self.fleet.switches()[msg.key]
            self.fleet.activate(key, msg.state)
            yield api_pb2.SwitchStateResponse(key=msg.key, state=key in self.fleet.active.requests)
        else:
            yield _HANDLED


    def settings_states(self):
        data = em_notification.preferences.data
        yield api_pb2.SwitchStateResponse(key=ENABLE_KEY, state=data["enabled"])
        yield self.fleet.selection_state()


class ControllerEndpoint:
    def __init__(self, servers, version):
        self.servers = servers
        self.version = version
        self.mac = ""
        self.azc = None
        self.client = self.listener = self.info = None
        from pathlib import Path
        self.enabled = False
        self.active = em_notification.ActiveNotifications(Path("data/notification-active.json"))
        self.winner = self.timer = None
        self.managed = em_managed.Managed()
        self.private = {}
        self.private_timer = None

    def refresh_managed(self):
        self.set_private(self.managed.snapshot(em_notification.preferences))

    def indicators(self, command=None):
        prefs = em_notification.preferences
        managed = self.managed
        if command:
            action, key = command["action"], command["key"]
            if action == "switch" and key in self.active.requests:
                self.activate(key, False)
                if self.client:
                    self.client._send_many(list(self.switch_states()))
            elif action == "manual" and key == "controller":
                self.set_enabled(False)
                if self.client:
                    self.client._send_many([api_pb2.SwitchStateResponse(key=RING_KEY, state=False)])
            elif action == "dot" and key in self.servers:
                server = self.servers[key]
                server.ring.configure(False)
                satellite = server.get_satellite()
                if satellite:
                    satellite._send_one(api_pb2.SwitchStateResponse(key=RING_KEY, state=False))
            else:
                managed.control(action, key)
                self.refresh_managed()
        names = {v.mac_address.replace(":", "").lower(): v.label for v in self.servers.values()}
        groups = {owner + ":" + key: dict(row, owner=owner, disabled=key in source.disabled,
                      targets=["All Dots" if d == "*" else names.get(d, d) for d in row["dots"]])
                  for owner, source in managed.sources.items() for key, row in source.groups.items()}
        active = []

        def add(action, key, style, owner, targets, until=0, label=""):
            active.append(dict(action=action, key=key, name=label + prefs.label(style),
                               priority=prefs.data["phases"][style]["priority"], owner=owner,
                               targets=targets, expires=until))
        for key, deadline in self.active.requests.items():
            add("switch", key, key, "Controller switch", ["All Dots"], deadline)
        if self.enabled:
            add("manual", "controller", prefs.data["style"], "Controller ring", ["All Dots"])
        for key, server in self.servers.items():
            if server.ring.enabled:
                add("dot", key, prefs.data["style"], "Dot ring", [server.label])
        for owner, source in managed.sources.items():
            for key, group, level in source.visible():
                style = em_notification.PRIORITY_STYLES[level]
                row = groups[owner + ":" + group]
                if style in prefs.available():
                    add("clear", owner + ":" + key, style, owner, row["targets"],
                        source.until, row["label"] + " · ")
        return dict(groups=groups, sources={k: v.until for k, v in managed.sources.items()},
                    mac=self.mac.replace(":", "").lower(),
                    levels={level: prefs.label(style) for level, style in em_notification.PRIORITY_STYLES.items()
                            if style in prefs.available()},
                    active=sorted(active, key=lambda row: -row["priority"]))

    def set_private(self, snapshot):
        # Leased snapshots expire if HA goes away. No inbox data is persisted.
        if self.private_timer:
            self.private_timer.cancel()
            self.private_timer = None
        if snapshot:
            self.private_timer = asyncio.get_running_loop().call_later(
                max(0, self.managed.next_deadline() - time.time()), self.refresh_managed)
        self.private = snapshot
        for server in self.servers.values():
            server.ring.groups = self.managed.groups
            server.ring.set_private(snapshot)

    def switches(self):
        import hashlib
        # Keep HA entity identities stable after renaming the built-in storage keys.
        stable = {'Priority · High': 2336163303, 'Priority · Medium': 4067885899, 'Priority · Low': 4033219006, 'Priority · Minimum': 3579880353}
        return {stable.get(key, int.from_bytes(hashlib.sha256(key.encode()).digest()[:4], "big") | 0x80000000): key
                for key in em_notification.preferences.available()}

    def switch_states(self):
        for code, key in self.switches().items():
            yield api_pb2.SwitchStateResponse(key=code, state=key in self.active.requests)

    def activate(self, key, enabled):
        requests = self.active.requests.copy()
        if enabled:
            timeout = em_notification.preferences.data["phases"][key]["autoClear"]
            requests[key] = time.time() + timeout if timeout else 0
        else:
            requests.pop(key, None)
        self.active.update(requests)
        self.reconcile(arrived=key if enabled else None)

    def expire(self):
        self.reconcile()
        if self.client:
            self.client._send_many(list(self.switch_states()))

    def reconcile(self, arrived=None):
        prefs = em_notification.preferences
        now = time.time()
        available = set(prefs.available())
        self.active.update({k: t for k, t in self.active.requests.items()
                            if k in available and (not t or t > now)})
        if self.timer:
            self.timer.cancel()
            self.timer = None
        deadline = min(filter(bool, self.active.requests.values()), default=None)
        if deadline:
            self.timer = asyncio.get_running_loop().call_later(max(0, deadline - now), self.expire)
        winner = self.active.winner(prefs.data, self.enabled)
        if winner != self.winner:
            self.winner = winner
            for server in self.servers.values():
                server.ring.set_broadcast(winner is not None, style=winner, announce=winner == arrived)

    def selection_state(self):
        prefs = em_notification.preferences
        return api_pb2.SelectStateResponse(key=STYLE_KEY, state=prefs.label(prefs.data["style"]))

    def select(self, label, publish=False):
        prefs = em_notification.preferences
        key = prefs.resolve(label)
        if key is not None and key != prefs.data["style"]:
            self.save(dict(prefs.data, style=key), publish=publish)

    def save(self, data, publish=False):
        prefs = em_notification.preferences
        old = prefs.options()
        previous = prefs.data["style"]
        prefs.save(data)
        self.refresh_managed()
        self.reconcile()
        options_changed = old != prefs.options()
        for server in self.servers.values():
            satellite = server.get_satellite()
            if satellite and "led_anim" in server.capabilities:
                if options_changed:
                    satellite.disconnect()
                elif previous != prefs.data["style"]:
                    try:
                        satellite._send_one(self.selection_state())
                    except Exception as exc:
                        log.debug("Notification selection push failed: %s", exc)
                        satellite.disconnect()
            if server.ring.broadcast or server.ring.enabled or server.ring.private_colors:
                server.ring.wake.set()
        if publish and self.client:
            if options_changed:
                # ESPHome enumerates options only during the handshake.
                self.client.close()
            else:
                self.client._send_many(list(self.client.settings_states()))

    def disconnected(self, client):
        if self.client is client:
            self.client = None

    def connect(self):
        if self.client is not None:
            return RejectProtocol()
        self.client = ControllerProtocol(self)
        return self.client

    def set_enabled(self, enabled):
        self.enabled = enabled
        self.reconcile(arrived=em_notification.preferences.data["style"] if enabled else None)

    async def start(self, host, azc, make_info):
        self.azc = azc
        from pathlib import Path
        from uuid import uuid4

        self.active.load(em_notification.preferences.available(), time.time())
        self.reconcile()
        identity = Path("data/controller-esphome-id")
        if not identity.exists():
            identity.write_text(uuid4().hex)
        loop = asyncio.get_running_loop()
        self.mac = await loop.run_in_executor(None, db.esphome_mac_for, identity.read_text().strip())
        port = (await loop.run_in_executor(None, db._esphome_port_base)) - 1
        self.listener = await serve(self.connect, host, port)
        info = make_info("controller", "EchoMuse Controller", port, self.mac)
        await self.azc.async_register_service(info, allow_name_change=True)
        self.info = info
        log.info("Controller ESPHome notifications listening on %s:%s", host, port)

    async def stop(self):
        if self.timer:
            self.timer.cancel()
            self.timer = None
        self.enabled = False
        self.winner = None
        self.set_private({})
        for server in self.servers.values():
            server.ring.set_broadcast(False)
        if self.client:
            self.client.close()
            self.client = None
        if self.listener:
            self.listener.close()
            await self.listener.wait_closed()
            self.listener = None
        if self.info and self.azc:
            try:
                await self.azc.async_unregister_service(self.info)
            except Exception:
                log.exception("Cannot unregister controller mDNS")
            self.info = None
