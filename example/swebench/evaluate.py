"""Grade tiny-go-harness SWE-bench predictions with the official harness.

This wraps ``swebench.harness.run_evaluation``, which builds Docker images per
repository, applies each patch, and reruns the instance's FAIL_TO_PASS and
PASS_TO_PASS tests. ``resolved`` is true only when every fail-to-pass test
starts failing and passes after the patch, while every pass-to-pass test keeps
passing.

Requirements:
  - Docker daemon running (the Go patch generator only needs git, but grading
    needs Docker).
  - ``pip install swebench`` in the Python environment that runs this script.

Usage:
  python example/swebench/evaluate.py \
    --predictions benchmark-results/swebench-<run>.predictions.jsonl
"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
import time
from pathlib import Path


def find_report(run_id: str) -> Path | None:
    root = Path("logs") / "run_evaluation" / run_id
    if not root.exists():
        return None
    reports = sorted(root.rglob("report.json"))
    return reports[0] if reports else None


def summarize(report_path: Path) -> None:
    data = json.loads(report_path.read_text(encoding="utf-8"))
    resolved = 0
    total = 0
    if isinstance(data, dict):
        resolved = int(data.get("resolved", 0))
        total = int(data.get("total", 0))
    print(f"Resolved: {resolved}/{total}")
    print(f"Report: {report_path}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Grade SWE-bench predictions")
    parser.add_argument("--predictions", required=True, help="*.predictions.jsonl from example/bench -suite swebench")
    parser.add_argument("--dataset-name", default="princeton-nlp/SWE-bench_Lite")
    parser.add_argument("--split", default="test")
    parser.add_argument("--max-workers", type=int, default=1)
    parser.add_argument("--run-id", default="")
    args = parser.parse_args()

    try:
        import swebench  # noqa: F401
    except ImportError:
        print("swebench is not installed. Run: pip install swebench", file=sys.stderr)
        return 2

    run_id = args.run_id or time.strftime("%Y%m%d-%H%M%S")
    command = [
        sys.executable,
        "-m",
        "swebench.harness.run_evaluation",
        "--dataset_name",
        args.dataset_name,
        "--split",
        args.split,
        "--predictions_path",
        args.predictions,
        "--max_workers",
        str(args.max_workers),
        "--run_id",
        run_id,
    ]
    print(" ".join(command))
    result = subprocess.run(command)
    if result.returncode != 0:
        return result.returncode

    report = find_report(run_id)
    if report is None:
        print(f"No report.json found under logs/run_evaluation/{run_id}", file=sys.stderr)
        return 1
    summarize(report)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
