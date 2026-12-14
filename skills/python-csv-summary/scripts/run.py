import csv
import json
import sys
from pathlib import Path

with Path(sys.argv[1]).open(encoding="utf-8-sig", newline="") as source:
    rows = csv.reader(source)
    print(json.dumps({"columns": next(rows, []), "rows": sum(1 for _ in rows)}, ensure_ascii=False))
