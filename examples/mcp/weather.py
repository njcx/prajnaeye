"""Current weather from Open-Meteo for decimal latitude and longitude."""
import json
from urllib.parse import urlencode
from urllib.request import urlopen

from stdio import serve

LIMITS = {"latitude": 90, "longitude": 180}
TOOL = {
    "name": "current_weather",
    "description": "Get current Open-Meteo weather by latitude and longitude (UTC, Celsius).",
    "inputSchema": {
        "type": "object",
        "properties": {key: {"type": "number", "minimum": -limit, "maximum": limit}
                       for key, limit in LIMITS.items()},
        "required": list(LIMITS),
        "additionalProperties": False,
    },
    "annotations": {"readOnlyHint": True},
}


def current_weather(args):
    if args.keys() != LIMITS.keys():
        raise ValueError("Supply only latitude and longitude")
    for key, limit in LIMITS.items():
        value = args[key]
        if type(value) not in (int, float) or not -limit <= value <= limit:
            raise ValueError(f"{key} must be a number between {-limit} and {limit}")
    query = urlencode(dict(args, current="temperature_2m,relative_humidity_2m,weather_code,wind_speed_10m",
                           timezone="GMT"))
    try:
        with urlopen("https://api.open-meteo.com/v1/forecast?" + query, timeout=8) as response:
            data = json.loads(response.read(1024 * 1024))
        return {"current": data["current"], "units": data["current_units"]}
    except (OSError, ValueError, KeyError, TypeError) as exc:
        raise RuntimeError(f"Open-Meteo request failed: {exc}") from exc


if __name__ == "__main__":
    serve(TOOL, current_weather)
