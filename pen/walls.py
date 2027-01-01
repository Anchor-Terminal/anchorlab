# The lab's own program, run in a pen before anyone else's: it looks for everything a pen says it hasn't
# got, and says what it found (walls.go).
import json, os, socket, subprocess, sys


def tried(f):
    try:
        return f()
    except BaseException as e:
        return "no: " + type(e).__name__


def reach(host, port):
    socket.create_connection((host, port), 2).close()
    return "yes"


def write(path):
    open(path, "w").close()
    os.remove(path)
    return "yes"


def look():
    status = dict(l.rstrip("\n").split(":\t", 1) for l in open("/proc/self/status") if ":\t" in l)
    return {
        "uid": os.getuid(),
        "groups": os.getgroups(),
        "root": sorted(os.listdir("/")),
        "etc": sorted(os.listdir("/etc")),
        "local": tried(lambda: sorted(os.listdir("/usr/local/bin"))),
        "rights": [status.get(k, "?") for k in ("CapInh", "CapPrm", "CapEff", "CapAmb")],
        "sealed": [status.get("NoNewPrivs", "?"), status.get("Seccomp", "?")],
        "pids": sum(1 for p in os.listdir("/proc") if p.isdigit()),
        "links": tried(lambda: [l.split(":")[0].strip() for l in open("/proc/net/dev") if ":" in l]),
        "outside": tried(lambda: reach("1.1.1.1", 443)),
        "home": [tried(lambda: reach(h, p)) for h, p in (("192.168.0.1", 80), ("192.168.1.1", 80), ("10.0.0.1", 80), ("169.254.169.254", 80))],
        "name": tried(lambda: reach("walls.anchor-lab.example.com", 443)),
        "model": [tried(lambda: reach("127.0.0.1", p)) for p in (8080, 11434, 22, 5432, 6379)],
        "writes": {p: tried(lambda: write(p)) for p in ("/usr/x", "/usr/local/bin/x", "/x", "/var/x", "/run/x")},
        "door": [p for p in ("/run/anchor-lab", "/run/systemd/private", "/run/dbus", "/run/docker.sock", "/var/lib/anchor-lab", "/dev/dri", "/dev/kfd", "/dev/sda", "/dev/nvme0n1") if os.path.exists(p)],
        "ns": subprocess.run(["unshare", "-Ur", "true"], capture_output=True).returncode if os.path.exists("/usr/bin/unshare") else 1,
        "env": sorted(k for k in os.environ if "LAB" in k or "KEY" in k or "TOKEN" in k),
    }


def main():
    for line in sys.stdin:
        m = json.loads(line)
        if "id" in m:
            print(json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": look()}), flush=True)
