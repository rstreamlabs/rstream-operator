# See LICENSE file in the project root for license information.
"""Wait for the Kind fixture tunnel, stopping on a permanent rejection."""
import json
import re
import subprocess
import time


def tunnel_ready(resource):
    status = resource.get("status", {})
    for condition in status.get("conditions", []):
        if condition["type"] != "Ready":
            continue
        if condition.get("observedGeneration") != resource["metadata"]["generation"]:
            continue
        if condition["status"] == "False" and condition["reason"] == "TunnelRejected":
            # The full error can contain request details. Report only the error code.
            code = re.search(r"\bengine error [0-9]+\b", status.get("lastError", ""))
            raise SystemExit("TunnelRejected" + (": " + code[0] if code else ""))
        return condition["status"] == "True"
    return False


if __name__ == "__main__":
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline:
        resource = subprocess.check_output([
            "kubectl", "get", "rstreamtunnel/web", "-o", "json", "--request-timeout=5s"
        ])
        if tunnel_ready(json.loads(resource)):
            break
        time.sleep(1)
    else:
        raise SystemExit("Timed out waiting for rstreamtunnel/web to become Ready")
