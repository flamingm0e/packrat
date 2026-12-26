#!/usr/bin/env python3
# Part of pangolin.sh: makes the test Pangolin server's owner account, the
# organization "home", the Newt site "vault-01" and an organization API
# key, through the dashboard's own API (as its setup pages do), and prints
# them as shell variables in /srv/pangolin/test.env (root only); a site
# and key already there are kept. Usage: pangolin-setup.py SETUP_TOKEN
import http.cookiejar, json, os, sys, urllib.request

ENV = "/srv/pangolin/test.env"
old = {}
if os.path.exists(ENV):
    for line in open(ENV):
        k, _, v = line.strip().partition("=")
        old[k] = v

BASE = "https://pangolin.example.test:9443/api/v1"
EMAIL, PASS = "admin@example.com", open("/srv/pangolin/admin-pass").read().strip()
jar = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))


def call(method, path, body=None, ok_fail=False):
    req = urllib.request.Request(BASE + path, method=method,
                                 data=json.dumps(body).encode() if body is not None else None,
                                 headers={"Content-Type": "application/json", "X-CSRF-Token": "x-csrf-protection"})
    try:
        with op.open(req) as r:
            return json.load(r).get("data")
    except urllib.error.HTTPError as e:
        msg = e.read().decode()
        if ok_fail:
            return None
        sys.exit(f"{method} {path}: {e.code} {msg}")


done = call("GET", "/auth/initial-setup-complete")
if not done or not done.get("complete"):
    call("PUT", "/auth/set-server-admin", {"email": EMAIL, "password": PASS, "setupToken": sys.argv[1]})
call("POST", "/auth/login", {"email": EMAIL, "password": PASS})
if call("GET", "/org/home", ok_fail=True) is None:
    call("PUT", "/org", {"orgId": "home", "name": "Home", "subnet": "100.90.128.0/20", "utilitySubnet": "100.96.128.0/20"})
sites = call("GET", "/org/home/sites")["sites"]
site = next((s for s in sites if s["name"] == "vault-01"), None)
secret = old.get("NEWT_SECRET", "")
if site is not None and (str(site["siteId"]) != old.get("SITE_ID") or not secret):
    call("DELETE", f"/site/{site['siteId']}")  # its secret is shown only once: a new site
    site = None
if site is not None:
    site["newtId"] = old["NEWT_ID"]
else:
    d = call("GET", "/org/home/pick-site-defaults")
    secret = d["newtSecret"]
    site = call("PUT", "/org/home/site", {"name": "vault-01", "type": "newt", "exitNodeId": d["exitNodeId"],
                                          "newtId": d["newtId"], "secret": secret, "address": d["clientAddress"]})
    site["newtId"] = d["newtId"]
keys = call("GET", "/org/home/api-keys")["apiKeys"]
key = old.get("API_KEY", "")
for k in keys:  # its secret is shown only once: a new key unless it's known
    if k["name"] == "packrat" and not key.startswith(k["apiKeyId"] + "."):
        call("DELETE", f"/org/home/api-key/{k['apiKeyId']}")
if any(key.startswith(k["apiKeyId"] + ".") for k in keys):
    kid = key.split(".")[0]
else:
    k = call("PUT", "/org/home/api-key", {"name": "packrat"})
    key, kid = k["apiKeyId"] + "." + k["apiKey"], k["apiKeyId"]
acts = ["listSites", "getSite", "listResources", "getResource", "createResource", "updateResource", "deleteResource",
        "createTarget", "updateTarget", "deleteTarget", "listTargets", "getTarget", "listOrgDomains", "getOrg",
        "getResourcePolicy", "setResourcePolicyUsers", "setResourcePolicyRoles"]
call("POST", f"/org/home/api-key/{kid}/actions", {"actionIds": acts})
fd = os.open(ENV, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    f.write(f"SITE_ID={site['siteId']}\nNEWT_ID={site['newtId']}\nNEWT_SECRET={secret}\nAPI_KEY={key}\n")
