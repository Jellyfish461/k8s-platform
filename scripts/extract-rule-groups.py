#!/usr/bin/env python3
import pathlib
import sys

import yaml


def main() -> int:
    if len(sys.argv) != 3:
        print("usage: extract-rule-groups.py <rendered.yaml> <output-dir>", file=sys.stderr)
        return 2
    source = pathlib.Path(sys.argv[1])
    output = pathlib.Path(sys.argv[2])
    output.mkdir(parents=True, exist_ok=True)
    count = 0
    with source.open("r", encoding="utf-8") as handle:
        for document in yaml.safe_load_all(handle):
            if not isinstance(document, dict) or document.get("kind") != "PrometheusRule":
                continue
            groups = (document.get("spec") or {}).get("groups")
            if not isinstance(groups, list) or not groups:
                name = (document.get("metadata") or {}).get("name", "unnamed")
                raise SystemExit(f"PrometheusRule {name} has no spec.groups")
            count += 1
            target = output / f"prometheus-rule-{count}.yaml"
            target.write_text(yaml.safe_dump({"groups": groups}, sort_keys=False), encoding="utf-8")
    if count == 0:
        raise SystemExit("no PrometheusRule documents found in rendered manifests")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
