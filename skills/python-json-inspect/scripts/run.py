import json
import sys
from pathlib import Path

data = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
print(json.dumps({"type": type(data).__name__, "keys": sorted(data) if isinstance(data, dict) else None}, ensure_ascii=False))
