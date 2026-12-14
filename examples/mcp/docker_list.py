"""List running and stopped containers using the active Docker CLI context."""
import json
import subprocess

from stdio import serve

TOOL = {
    "name": "list_containers",
    "description": "List running and stopped Docker containers without modifying them.",
    "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
    "annotations": {"readOnlyHint": True},
}


def list_containers(args):
    if args:
        raise ValueError("list_containers takes no arguments")
    try:
        result = subprocess.run(["docker", "container", "ls", "--all", "--format", "{{json .}}"],
                                capture_output=True, encoding="utf-8", timeout=8, check=True)
        return [json.loads(line) for line in result.stdout.splitlines() if line.strip()]
    except FileNotFoundError as exc:
        raise RuntimeError("Docker CLI not found on PATH") from exc
    except subprocess.CalledProcessError as exc:
        raise RuntimeError(f"Docker list failed: {exc.stderr.strip()[:500] or exc.returncode}") from exc
    except (OSError, ValueError, subprocess.TimeoutExpired) as exc:
        raise RuntimeError(f"Docker list failed: {exc}") from exc


if __name__ == "__main__":
    serve(TOOL, list_containers)
