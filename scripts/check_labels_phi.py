#!/usr/bin/env python3
"""Hold the sample labels (labels/testdata/*.publication.json) to a running PHI Control.

The Go tests hold the conversion to what it wrote before; only PHI can say whether it prints that. This publishes each sample, sends it
again, draws it for both printer languages, with and without the optional values, and sends values the parameter schema must refuse.
Nothing is printed. The published versions are withdrawn at the end; use a tenant that is for testing.

Usage: PHI_API_KEY=... python3 -I scripts/check_labels_phi.py http://127.0.0.1:8492 [--tenant label-check] [--save DIR]
"""
import argparse
import json
import os
import pathlib
import sys
import time
import urllib.error
import urllib.request

args = argparse.ArgumentParser()
args.add_argument("url")
args.add_argument("--tenant", default="label-check")
args.add_argument("--save", type=pathlib.Path, help="keep the drawn labels here")
opts = args.parse_args()
headers = {"X-API-Key": os.environ["PHI_API_KEY"], "X-Tenant-ID": opts.tenant, "X-User-ID": "label-check", "X-Phi-Roles": "designer",
           "Content-Type": "application/json"}
failed = 0


def call(method, path, body=None):
    request = urllib.request.Request(opts.url.rstrip("/") + path, method=method, headers=headers, data=None if body is None else json.dumps(body).encode())
    try:
        with urllib.request.urlopen(request, timeout=20) as answer:
            return answer.status, answer.read()
    except urllib.error.HTTPError as refused:
        return refused.code, refused.read()


def check(name, got, want, answer=b""):
    global failed
    ok = got in want
    failed += not ok
    print(f"{'ok  ' if ok else 'FAIL'}  {name}: {got}" + ("" if ok else f", expected {want}: {answer[:400].decode(errors='replace')}"))


run = str(int(time.time()))
for file in sorted((pathlib.Path(__file__).parent.parent / "labels" / "testdata").glob("*.publication.json")):
    label, name = json.loads(file.read_text(encoding="utf-8")), file.name.split(".")[0]
    version = f"/v1/templates/{name}-{run}/versions/1"
    publication = {"name": f"{name} {run}", "source_format": "phi-node-ir", "source": label["source"], "source_checksum": label["source_checksum"],
                   "compiler_version": label["compiler_version"], "profile": "L", "schema_json": label["schema_json"]}
    status, answer = call("PUT", version, publication)
    check(f"{name}: published", status, (201,), answer)
    status, answer = call("PUT", version, publication)
    check(f"{name}: sent again", status, (200,), answer)

    def draw(parameters, language):
        return call("POST", "/v1/previews", {"source": label["source"], "compiler_version": label["compiler_version"],
                                             "schema_json": label["schema_json"], "parameters": parameters, "output_format": language})

    sample, schema = label["parameters"], label["schema_json"]
    needed = {k: v for k, v in sample.items() if k in schema["required"]}
    for language in ("zpl", "tspl"):
        for what, parameters in (("samples", sample), ("required values only", needed),
                                 ("empty optional values", needed | {k: "" for k in schema["properties"] if k not in needed})):
            status, answer = draw(parameters, language)
            check(f"{name}: drawn for {language}, {what}", status, (200,), answer)
            if opts.save and status == 200:
                opts.save.mkdir(parents=True, exist_ok=True)
                (opts.save / f"{name}-{language}-{what.replace(' ', '-')}.png").write_bytes(answer)
    first = schema["required"][0]
    dates = {k for k, v in schema["properties"].items() if "date" in json.dumps(v.get("anyOf", v.get("format", "")))}
    for what, parameters in (*((f"30 February as {k}", sample | {k: "2027-02-30"}) for k in dates),
                             ("a required value missing", {k: v for k, v in sample.items() if k != first}), ("a required value empty", sample | {first: ""}),
                             ("a control character", sample | {first: "A\tB"}), ("a value nobody declared", sample | {"undeclared": "1"}),
                             ("a number for a text", sample | {first: 12.0}), ("a null", sample | {first: None})):
        status, answer = draw(parameters, "zpl")
        check(f"{name}: refused, {what}", status, (400, 422), answer)
    status, answer = call("POST", version + "/withdraw")
    check(f"{name}: withdrawn", status, (200,), answer)

print("FAILED" if failed else "all as expected")
sys.exit(bool(failed))
