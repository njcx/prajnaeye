"""Offline MCP wire checks. Run with python3 -B smoke.py."""
import json
from pathlib import Path
import subprocess
import sys

HERE = Path(__file__).resolve().parent


def check(script, tool, args, invalid, fixture, expected):
    messages = [
        {"id": 1, "method": "initialize", "params": {"protocolVersion": "2024-11-05",
         "capabilities": {}, "clientInfo": {"name": "smoke", "version": "1"}}},
        {"method": "notifications/initialized"},
        {"id": 2, "method": "tools/list"},
        {"id": 3, "method": "tools/call", "params": {"name": tool, "arguments": args}},
        {"id": 4, "method": "tools/call", "params": {"name": tool, "arguments": invalid}},
        {"id": 5, "method": "tools/call", "params": {"name": "unknown"}},
    ]
    runner = "import runpy\n" + fixture + f"\nrunpy.run_path({script!r}, run_name='__main__')"
    result = subprocess.run([sys.executable, "-B", "-c", runner], cwd=HERE,
                            input="".join(json.dumps(dict(m, jsonrpc="2.0")) + "\n" for m in messages),
                            capture_output=True, text=True, timeout=15, check=True)
    replies = [json.loads(line) for line in result.stdout.splitlines()]
    assert [r["id"] for r in replies] == [1, 2, 3, 4, 5], replies
    assert all(r["jsonrpc"] == "2.0" for r in replies)
    init, listed, success, failure, unknown = replies
    assert init["result"]["protocolVersion"] == "2024-11-05"
    assert "tools" in init["result"]["capabilities"]
    assert [t["name"] for t in listed["result"]["tools"]] == [tool]
    assert not success["result"]["isError"]
    assert json.loads(success["result"]["content"][0]["text"]) == expected
    assert failure["result"]["isError"]
    assert unknown["error"]["code"] == -32602
    print(f"{script}: passed")


if __name__ == "__main__":
    check("weather.py", "current_weather", {"latitude": 1, "longitude": 2},
          {"latitude": True, "longitude": 2}, """
import io
import urllib.request

def forecast(url, timeout):
    assert url.startswith('https://api.open-meteo.com/v1/forecast?latitude=1&longitude=2&')
    return io.BytesIO(b'{"current":{"temperature_2m":20},"current_units":{"temperature_2m":"C"}}')

urllib.request.urlopen = forecast
""", {"current": {"temperature_2m": 20}, "units": {"temperature_2m": "C"}})
    check("docker_list.py", "list_containers", {}, {"command": "stop"}, """
import subprocess

def docker(argv, **kwargs):
    assert argv == ['docker', 'container', 'ls', '--all', '--format', '{{json .}}']
    return subprocess.CompletedProcess(argv, 0, '{"Names":"demo"}\\n', '')

subprocess.run = docker
""", [{"Names": "demo"}])
