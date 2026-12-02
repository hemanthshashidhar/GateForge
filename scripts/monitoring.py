"""Verify that the local scrape target and provisioned Grafana dashboard are live."""
import base64
import json
import os
import time
import urllib.request

auth = base64.b64encode(("admin:" + os.getenv("GRAFANA_PASSWORD", "local-grafana-example")).encode()).decode()
deadline = time.monotonic() + 60
while True:
    try:
        with urllib.request.urlopen("http://127.0.0.1:9090/api/v1/query?query=up%7Bjob%3D%22gateforge%22%7D", timeout=3) as response:
            samples = json.load(response)["data"]["result"]
        req = urllib.request.Request("http://127.0.0.1:3000/api/dashboards/uid/gateforge",
                                     headers={"Authorization": "Basic " + auth})
        with urllib.request.urlopen(req, timeout=3) as response:
            dashboard = json.load(response)["dashboard"]
        if samples and samples[0]["value"][1] == "1" and len(dashboard["panels"]) == 8:
            print("Prometheus scrape up; Grafana served GateForge with eight provisioned panels.")
            break
    except (OSError, ValueError, KeyError) as error:
        last_error = str(error)
    if time.monotonic() >= deadline:
        raise SystemExit("monitoring verification timed out: " + globals().get("last_error", "scrape target down"))
    time.sleep(1)
