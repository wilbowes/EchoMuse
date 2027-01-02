"""The relay's rules on the controller side (docs/relay-security.md)."""

import asyncio
import inspect
import json
from types import SimpleNamespace

import pytest

import em_db as db
import em_link_gate
import em_linkauth
import em_relay
import em_relay_service
import em_state

GOOD = dict(presented="t", expected="t", confirmed=True, enabled=True)


def test_relayed_needs_everything():
    assert em_linkauth.decide_relayed(**GOOD).ok


@pytest.mark.parametrize("change", [
    {"enabled": False}, {"confirmed": False}, {"presented": None},
    {"presented": ""}, {"presented": "x"}, {"presented": "é"}, {"expected": None},
    {"expected": None, "presented": None}, {"expected": "", "presented": ""},
])
def test_relayed_refuses_anything_less(change):
    assert not em_linkauth.decide_relayed(**{**GOOD, **change}).ok


def test_relayed_never_uses_the_lan_rules():
    src = inspect.getsource(em_link_gate._relay_auth_ok)
    assert "decide_relayed(" in src and "decide(" not in src.replace("decide_relayed(", "")


@pytest.fixture
def fresh(tmp_path):
    db.init(str(tmp_path / "t.db"))
    db.register_new_device("G0X", "192.0.2.4", "v1")
    db.approve_device("G0X", "Nan's", None)
    db.set_device_token("G0X", "tok")
    return db


def _set(**cols):
    with db._tx() as c:
        for k, v in cols.items():
            c.execute(f"UPDATE devices SET {k} = ? WHERE device_id = 'G0X'", (v,))


def test_off_by_default_and_listed_only_when_proved(fresh):
    key = "A" * 43 + "="
    _set(relay_key=key)
    assert not db.relay_enabled("G0X") and db.relay_keys() == []
    _set(relay_enabled=1)
    assert db.relay_enabled("G0X") and db.relay_keys() == []  # token never shown
    db.confirm_device_token("G0X", "tok")
    assert db.relay_keys() == [key]
    db.clear_device_token("G0X")
    assert db.relay_keys() == []


def test_unapproved_or_unknown_is_not_enabled(fresh):
    _set(relay_enabled=1, approved=0)
    assert not db.relay_enabled("G0X") and not db.relay_enabled("nobody")


@pytest.mark.parametrize("host,ok", [
    ("relay.example.com", True), ("192.0.2.1", False), ("[2001:db8::1]", False),
    ("localhost", False), ("relay.example.com/x", False), ("user@relay.example", False),
    ("relay.example:443", False), ("", False), ("-a.example", False),
])
def test_relay_host(host, ok):
    assert (em_relay.host_problem(host) is None) == ok


@pytest.mark.parametrize("key,ok", [
    ("A" * 43 + "=", True), ("A" * 42 + "B=", False), ("A" * 43, False),
    ("A" * 44, False), (None, False), ("A" * 43 + "=\n", False),
])
def test_valid_key_has_one_spelling(key, ok):
    assert em_relay.valid_key(key) == ok


def test_home_key_is_private_and_kept(tmp_path):
    a = em_relay.load_home_key(str(tmp_path))
    assert (tmp_path / "relay.key").stat().st_mode & 0o777 == 0o600
    assert em_relay.home_id(a) == em_relay.home_id(em_relay.load_home_key(str(tmp_path)))


def test_a_damaged_home_key_is_not_replaced(tmp_path):
    (tmp_path / "relay.key").write_text("junk")
    with pytest.raises(ValueError):
        em_relay.load_home_key(str(tmp_path))


class _Ws:
    """Enough of a server connection for the handlers' first steps."""
    remote_address = ("192.0.2.9", 5)

    def __init__(self, path="/control", first=None, token=None):
        self.transport = SimpleNamespace(get_extra_info=lambda _n: None, abort=self._abort)
        self.protocol = SimpleNamespace(max_message_size=0)
        self.request = SimpleNamespace(path=path, headers={"X-EM-Token": token} if token else {})
        self.first, self.sent, self.closed = first, [], False

    def _abort(self):
        self.closed = True

    async def recv(self):
        return json.dumps(self.first)

    async def send(self, m):
        self.sent.append(json.loads(m))

    async def close(self, *a, **k):
        self.closed = True


@pytest.mark.parametrize("control,plane,ok", [
    (True, True, True), (False, False, True), (True, False, False), (False, True, False)])
def test_planes_stay_on_one_side_of_the_relay(control, plane, ok):
    c, d = _Ws(), _Ws("/data")
    for ws, relayed in ((c, control), (d, plane)):
        if relayed:
            em_link_gate.mark_relayed(ws)
    device = SimpleNamespace(control_ws=c, secure=True)
    assert (em_link_gate.not_from_control(device, d, True) is None) == ok


def test_an_approved_pairing_cannot_be_taken_over_the_relay(fresh, monkeypatch):
    """At home an approval clears the token and admits the Echo without one."""
    em_controller = pytest.importorskip("em_controller")
    import em_pairing
    _set(relay_enabled=1)
    fresh.confirm_device_token("G0X", "tok")
    monkeypatch.setattr(em_pairing, "approved", lambda _d: True)
    ws = _Ws(first={"type": "register", "device_id": "G0X", "pairing": True})
    em_link_gate.mark_relayed(ws)
    asyncio.run(em_controller._route(ws, secure=True))
    assert ws.closed and ws.sent == [{"type": "refused"}]
    assert fresh.get_device_link_auth("G0X") == ("tok", True)


def test_pair_requests_over_the_relay_are_ignored(monkeypatch):
    em_controller = pytest.importorskip("em_controller")
    asked = []

    async def note(*a):
        asked.append(a)
    monkeypatch.setattr(em_controller.api, "notify_pair_request", note)
    ws = _Ws()
    em_link_gate.mark_relayed(ws)
    asyncio.run(em_controller._on_pair_request(SimpleNamespace(device_id="G0X", control_ws=ws), {}))
    assert asked == []


def test_a_streaming_echo_is_refused_at_the_gate(fresh, monkeypatch):
    _set(relay_enabled=1)
    fresh.confirm_device_token("G0X", "tok")

    async def ask():
        return await em_link_gate._relay_auth_ok("tok", "G0X", "control")
    for mode, ok in (("on", True), ("off", False), ("shadow", False), (None, False)):
        monkeypatch.setattr(db, "get_effective_device_config", lambda _d, m=mode: {"owwOnDevice": m})
        assert asyncio.run(ask()) == ok, mode


class _Echo:
    def __init__(self, relayed=False, secure=True, token="tok", caps=("relay",)):
        self.device_id, self.secure, self.capabilities = "G0X", secure, list(caps)
        self.control_ws, self.sent = _Ws(token=token), []
        if relayed:
            em_link_gate.mark_relayed(self.control_ws)

    async def send_control(self, m):
        self.sent.append(m)


KEY = "A" * 43 + "="


@pytest.mark.parametrize("kw", [
    {"relayed": True}, {"secure": False}, {"token": None}, {"token": "x"}])
def test_a_key_is_taken_only_at_home_from_the_echo_itself(fresh, kw):
    asyncio.run(em_relay_service.on_relay_key(_Echo(**kw), {"key": KEY}))
    assert db.get_device("G0X")["relay_key"] is None


def test_a_good_key_is_stored_and_a_bad_one_is_not(fresh):
    asyncio.run(em_relay_service.on_relay_key(_Echo(), {"key": "nope"}))
    assert db.get_device("G0X")["relay_key"] is None
    asyncio.run(em_relay_service.on_relay_key(_Echo(), {"key": KEY}))
    assert db.get_device("G0X")["relay_key"] == KEY


def test_the_switch_says_why_it_will_not_turn_on(fresh, monkeypatch):
    def turn_on(echo):
        monkeypatch.setitem(em_state.devices, "G0X", echo)
        return asyncio.run(em_relay_service.set_enabled("G0X", True))
    assert "at home" in turn_on(_Echo(relayed=True)) and "at home" in turn_on(_Echo(secure=False))
    assert "firmware" in turn_on(_Echo(caps=()))
    assert "No relay" in turn_on(_Echo())
    db.set_config(em_relay_service.HOST_KEY, "relay.example.com")
    monkeypatch.setattr(db, "relay_listening_ok", lambda _d: False)
    assert "Listening" in turn_on(_Echo())
    assert not db.relay_enabled("G0X")
    monkeypatch.setattr(db, "relay_listening_ok", lambda _d: True)
    assert turn_on(_Echo()) is None and db.relay_enabled("G0X")


def test_switching_off_cuts_a_remote_echo_at_once(fresh, monkeypatch):
    _set(relay_enabled=1)
    echo = _Echo(relayed=True)
    em_link_gate.claim_relayed(echo.control_ws, "G0X")
    monkeypatch.setitem(em_state.devices, "G0X", echo)
    assert asyncio.run(em_relay_service.set_enabled("G0X", False)) is None
    assert echo.control_ws.closed and not db.relay_enabled("G0X")


def test_a_remote_echo_is_not_told_to_cut_itself_off(fresh):
    echo = _Echo(relayed=True)
    asyncio.run(em_relay_service.tell(echo))
    assert echo.sent == []
