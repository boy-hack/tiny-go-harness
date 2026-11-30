"""Grade one SWE-bench instance with the official Docker harness.

This is the verifier used by the DAG run mode. ``prove_end`` shells out to this
script, which builds the instance's base/environment images once and then runs
the official eval script in a container. It returns a single JSON line on
stdout:

    {"resolved": bool, "completed": bool, "test_output": str}

Usage:
  python cmd/swebench/grade_one.py --instance <row.json> --patch <patch.diff> \
      --run-id <id> [--timeout 1800]
"""

from __future__ import annotations

import sys

# The official swebench grading code opens test output with the locale's
# default codec (GBK on Chinese Windows) and crashes on UTF-8 bytes. Re-run
# under UTF-8 mode so every open() and stream defaults to UTF-8.
if not sys.flags.utf8_mode:
    import os

    os.execv(sys.executable, [sys.executable, "-X", "utf8", *sys.argv])

import argparse
import json
import time
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--instance", required=True)
    parser.add_argument("--patch", required=True)
    parser.add_argument("--run-id", required=True)
    parser.add_argument("--timeout", type=int, default=1800)
    parser.add_argument("--result", required=True, help="path to write the JSON result line")
    args = parser.parse_args()

    try:
        import docker  # noqa: F401
        from swebench.harness import run_evaluation
        from swebench.harness.test_spec.test_spec import make_test_spec
    except ImportError as exc:  # pragma: no cover
        _write_result(args.result, {"resolved": False, "completed": False, "test_output": f"missing dependency: {exc}"})
        return 2

    instance = json.loads(Path(args.instance).read_text(encoding="utf-8"))
    model_patch = Path(args.patch).read_text(encoding="utf-8")
    if not model_patch.strip():
        _write_result(args.result, {"resolved": False, "completed": False, "test_output": "empty patch"})
        return 0

    try:
        spec = make_test_spec(instance)
        client = docker.from_env()
        # Pull/build the shared base + env images once per repo/version.
        run_evaluation.build_env_images(client, [spec], force_rebuild=False, max_workers=1)
        pred = {
            "instance_id": spec.instance_id,
            "model_name_or_path": "tiny-go-harness-dag",
            "model_patch": model_patch,
        }
        report = run_evaluation.run_instance(
            spec,
            pred,
            rm_image=False,
            force_rebuild=False,
            client=client,
            run_id=args.run_id,
            timeout=args.timeout,
        )
    except Exception as exc:  # noqa: BLE001
        _write_result(args.result, {"resolved": False, "completed": False, "test_output": f"grader error: {exc}"})
        return 1

    test_output = ""
    log_dir = run_evaluation.RUN_EVALUATION_LOG_DIR / args.run_id / "tiny-go-harness-dag" / spec.instance_id
    test_output_path = log_dir / run_evaluation.LOG_TEST_OUTPUT
    if test_output_path.exists():
        test_output = test_output_path.read_text(encoding="utf-8", errors="replace")
        # The official script prints markers around the pytest section; keep the tail.
        tail = test_output[-12000:]
        test_output = tail

    _write_result(args.result, {
        "resolved": bool(report.get("resolved", False)),
        "completed": bool(report.get("completed", False)),
        "test_output": test_output,
    })
    return 0


def _write_result(path: str, payload: dict) -> None:
    Path(path).write_text(json.dumps(payload), encoding="utf-8")


if __name__ == "__main__":
    raise SystemExit(main())
