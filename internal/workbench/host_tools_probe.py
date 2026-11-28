# Checks, from inside the environment, the whole way to the tools on the
# user's computer, and records the outcome where the relay and other local
# helpers read it. Nothing about the user's computer is written or printed.
# REQUEST, a JSON string defined by the line placed before this script, is
# {"token": ..., "port": ..., "local": n}, where local is the first segment
# the computer itself found failing (0 if none); the token so never appears
# on a command line.
# Prints the verdict as JSON: {"ok": bool, "segment": n}.
import json
import os
import socket
import tempfile
import time
from pathlib import Path

RELAY = 1
FORWARD = 2
BRIDGE = 3
PROCESS = 4

STATE_DIR = Path.home() / ".local/share/mcp-relay"
STATUS = STATE_DIR / "computer.status.json"
ENDPOINT = Path.home() / ".config/mcp-relay/computer.json"


def relay_ok(token, port):
    """The endpoint a relay uses, if one is configured, must name this port and token."""
    if not ENDPOINT.exists():
        return True
    try:
        endpoint = json.loads(ENDPOINT.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return False
    url = endpoint.get("url", "") if isinstance(endpoint, dict) else ""
    headers = endpoint.get("headers", {}) if isinstance(endpoint, dict) else {}
    return url.rstrip("/").endswith(":%d" % port) and headers.get("Authorization") == "Bearer " + token


def probe(token, port, timeout=5.0):
    """Returns 0 when the bridge answers healthy, else the first failing segment."""
    request = (
        "GET /health HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nAuthorization: Bearer %s\r\nConnection: close\r\n\r\n" % (port, token)
    ).encode()
    try:
        connection = socket.create_connection(("127.0.0.1", port), timeout=timeout)
    except ConnectionRefusedError:
        # Nothing holds the port: the forward is not there.
        return FORWARD
    except OSError:
        return FORWARD
    data = b""
    try:
        connection.settimeout(timeout)
        connection.sendall(request)
        while True:
            chunk = connection.recv(4096)
            if not chunk:
                break
            data += chunk
            if len(data) > 65536:
                break
    except OSError:
        # Accepted but not answered: something past the port is stuck.
        return BRIDGE
    finally:
        connection.close()
    head, _, body = data.partition(b"\r\n\r\n")
    if not head:
        # Closed at once: the forward is up but nothing answers behind it.
        return BRIDGE
    status = head.split(b"\r\n", 1)[0].split(b" ")
    if len(status) < 2 or status[1] != b"200":
        # Answered by something that is not these tools.
        return FORWARD
    if b"chunked" in head.lower():
        body = body.split(b"\r\n", 1)[1] if b"\r\n" in body else body
    try:
        health = json.loads(body.decode("utf-8", "replace").strip().split("\r\n")[0])
    except ValueError:
        return BRIDGE
    if health.get("ok") is True:
        return 0
    return PROCESS if health.get("segment") == PROCESS else BRIDGE


def verdict(local, guest):
    """Combines what the computer and the environment each found."""
    if guest == 0:
        return local
    if guest == BRIDGE and local == 0:
        # The bridge answers the computer itself, so the way to it is stuck.
        return FORWARD
    if guest == FORWARD and local == BRIDGE:
        return BRIDGE
    return guest


def previous_status():
    try:
        status = json.loads(STATUS.read_text(encoding="utf-8"))
        return status if isinstance(status, dict) else {}
    except (OSError, ValueError):
        return {}


def write_status(segment, now):
    previous = previous_status()
    status = {"ok": segment == 0, "segment": segment, "checked": int(now), "recovering": segment != 0}
    if segment != 0:
        same = previous.get("ok") is False and previous.get("segment") == segment
        status["since"] = int(previous.get("since", now)) if same else int(now)
    STATE_DIR.mkdir(parents=True, exist_ok=True)
    handle, temporary = tempfile.mkstemp(dir=STATE_DIR, prefix=".computer.status.")
    try:
        with os.fdopen(handle, "w", encoding="utf-8") as output:
            json.dump(status, output)
        os.chmod(temporary, 0o644)
        os.replace(temporary, STATUS)
    except BaseException:
        os.unlink(temporary)
        raise


def main(text):
    request = json.loads(text)
    token, port, local = request["token"], int(request["port"]), int(request.get("local") or 0)
    if local == BRIDGE:
        # The computer could not reach its own bridge: nothing past it to try.
        segment = BRIDGE
    elif not relay_ok(token, port):
        segment = RELAY
    else:
        segment = verdict(local, probe(token, port))
    write_status(segment, time.time())
    print(json.dumps({"ok": segment == 0, "segment": segment}))


if __name__ == "__main__":
    main(REQUEST)  # noqa: F821
