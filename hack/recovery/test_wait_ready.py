# See LICENSE file in the project root for license information.
import unittest

from wait_ready import tunnel_ready


def tunnel(reason, ready="False", generation=2):
    return {
        "metadata": {"generation": 2},
        "status": {
            "lastError": "create tunnel: engine error 2030: private fixture detail",
            "conditions": [{
                "type": "Ready",
                "status": ready,
                "reason": reason,
                "observedGeneration": generation,
            }],
        },
    }


class TunnelReadiness(unittest.TestCase):
    def test_wait_for_current_generation(self):
        self.assertFalse(tunnel_ready({"metadata": {"generation": 2}}))
        self.assertFalse(tunnel_ready(tunnel("TunnelRejected", generation=1)))
        self.assertFalse(tunnel_ready(tunnel("Ready", "True", generation=1)))
        self.assertFalse(tunnel_ready(tunnel("WaitingForDeployment")))
        self.assertTrue(tunnel_ready(tunnel("Ready", "True")))

    def test_permanent_rejection_only_reports_the_code(self):
        with self.assertRaisesRegex(SystemExit, "^TunnelRejected: engine error 2030$"):
            tunnel_ready(tunnel("TunnelRejected"))
        resource = tunnel("TunnelRejected")
        resource["status"]["lastError"] = "private fixture detail"
        with self.assertRaisesRegex(SystemExit, "^TunnelRejected$"):
            tunnel_ready(resource)
