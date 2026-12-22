"""Project a matching pair of models.dev files into the offline limits catalog."""

import argparse
import json
import os
import re
import tempfile
from pathlib import Path


DEST = Path(__file__).resolve().parents[1] / "internal/modelcatalog/data"
MODEL = re.compile(r"[@~]?[A-Za-z0-9][A-Za-z0-9._~:@/-]*")
PROVIDER = re.compile(r"[a-z0-9][a-z0-9._-]{0,63}")
API = re.compile(r"(?i:https)://([a-zA-Z0-9.-]+)(?::([0-9]{1,5}))?(/[a-zA-Z0-9._~/-]*)?")


def checked_map(obj, label):
    if not isinstance(obj, dict) or not obj:
        raise SystemExit(f"empty or invalid {label}")
    return obj


def limits(key, model):
    if (not MODEL.fullmatch(key) or len(key) > 128 or "//" in key or
            checked_map(model, key).get("id") != key):
        raise SystemExit(f"invalid model ID: {key!r}")
    limit = checked_map(model.get("limit"), f"{key} limit")
    result = {"context": limit.get("context"), "output": limit.get("output", 0)}
    for field, value in result.items():
        if type(value) is not int or not 0 <= value < 1 << 63:
            raise SystemExit(f"invalid {key} limit.{field}")
    return result


def endpoint(api):
    # Exclude templates, credentials, query strings and non-HTTPS endpoints.
    match = API.fullmatch(api) if isinstance(api, str) else None
    if not match or match[2] and not 0 < int(match[2]) <= 65535:
        return ""
    port = "" if match[2] in (None, "443") else ":" + match[2]
    path = (match[3] or "").rstrip("/")
    return "https://" + match[1].lower() + port + ("" if path == "/v1" else path)


def project(models, catalog):
    if checked_map(catalog, "catalog").get("models") != checked_map(models, "models"):
        raise SystemExit("models.json and catalog.json must describe the same snapshot")
    base = {key: {"id": key, "limit": limits(key, row)} for key, row in models.items()}
    targets = {key for key, row in base.items() if row["limit"]["context"]}
    if not targets or len({key.lower() for key in base}) != len(base):
        raise SystemExit("missing positive window or duplicate normalized model ID")
    services = {}
    for key, provider in checked_map(catalog.get("providers"), "providers").items():
        if not PROVIDER.fullmatch(key) or checked_map(provider, key).get("id") != key:
            raise SystemExit(f"invalid provider ID: {key!r}")
        api = endpoint(provider.get("api"))
        rows = {}
        for name, row in checked_map(provider.get("models"), f"{key} models").items():
            values = limits(name, row)
            if not values["context"]:
                continue
            target = row.get("canonical_model_id")
            if isinstance(target, str) and target in targets:
                values["canonical_id"] = target
            elif not api:
                continue
            rows[name] = values
        if rows:
            services[key] = {"models": rows}
            if api:
                services[key]["api"] = api
    return base, checked_map(services, "services")


def publish(name, data):
    payload = json.dumps(data, sort_keys=True, ensure_ascii=False, separators=(",", ":")).encode()
    tmp = tempfile.NamedTemporaryFile(dir=DEST, delete=False)
    path = Path(tmp.name)
    try:
        with tmp:
            tmp.write(payload)
            tmp.flush()
            os.fsync(tmp.fileno())
        path.chmod(0o644)
        path.replace(DEST / name)
    finally:
        path.unlink(missing_ok=True)
    print(f"{name}: {len(payload)} bytes")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("models", type=Path)
    parser.add_argument("catalog", type=Path)
    args = parser.parse_args()
    base, services = project(json.loads(args.models.read_bytes()), json.loads(args.catalog.read_bytes()))
    publish("models.json", base)
    publish("services.json", services)
    print(f"{len(base)} models, {sum(len(s['models']) for s in services.values())} service models")
