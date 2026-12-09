#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Cloudflare Tunnel & Subdomain Registration Helper
# ==============================================================================
# Registers api.<domain> (Production) and api-staging.<domain> (Staging)
# using Cloudflare Tunnel (remotely-managed) + Proxied CNAME DNS records.
#
# Required env:
#   CF_API_TOKEN   Cloudflare API Token (Zone:DNS:Edit + Account:Cloudflare Tunnel:Edit)
#   CF_DOMAIN      Root domain already active on Cloudflare (e.g. zentrix.io)
#
# Optional env:
#   PROD_SUBDOMAIN Production subdomain label (default: api)
#   STAG_SUBDOMAIN Staging subdomain label    (default: api-staging)
#   TOPOLOGY       single-vps | split-vps     (default: single-vps)
#   DRY_RUN        true | false               (default: false)
# ==============================================================================
set -euo pipefail

PROD_SUBDOMAIN="${PROD_SUBDOMAIN:-api}"
STAG_SUBDOMAIN="${STAG_SUBDOMAIN:-api-staging}"
TOPOLOGY="${TOPOLOGY:-single-vps}"
DRY_RUN="${DRY_RUN:-false}"

for arg in "$@"; do
    case "$arg" in
        --dry-run) DRY_RUN="true" ;;
        --help|-h)
            sed -n '2,18p' "$0"
            exit 0
            ;;
        *)
            echo "Unknown argument: $arg" >&2
            exit 1
            ;;
    esac
done

if [[ -z "${CF_DOMAIN:-}" ]]; then
    echo "[ERROR] CF_DOMAIN is required (e.g. CF_DOMAIN=example.com)." >&2
    exit 1
fi

if [[ "${DRY_RUN}" != "true" && -z "${CF_API_TOKEN:-}" ]]; then
    echo "[ERROR] CF_API_TOKEN is required unless --dry-run is specified." >&2
    exit 1
fi

if [[ "${TOPOLOGY}" != "single-vps" && "${TOPOLOGY}" != "split-vps" ]]; then
    echo "[ERROR] TOPOLOGY must be 'single-vps' or 'split-vps' (got: ${TOPOLOGY})." >&2
    exit 1
fi

PROD_HOST="${PROD_SUBDOMAIN}.${CF_DOMAIN}"
STAG_HOST="${STAG_SUBDOMAIN}.${CF_DOMAIN}"

if [[ "${DRY_RUN}" == "true" ]]; then
    echo "[DRY-RUN] Domain:     ${CF_DOMAIN}"
    echo "[DRY-RUN] Topology:   ${TOPOLOGY}"
    echo "[DRY-RUN] Production: https://${PROD_HOST} -> http://ingress:8000"
    if [[ "${TOPOLOGY}" == "single-vps" ]]; then
        echo "[DRY-RUN] Staging:    https://${STAG_HOST} -> http://host.docker.internal:8001 (shared tunnel: zentrix-tunnel)"
    else
        echo "[DRY-RUN] Staging:    https://${STAG_HOST} -> http://ingress-staging:8001 (dedicated tunnel: zentrix-staging)"
    fi
    exit 0
fi

export PROD_HOST STAG_HOST TOPOLOGY

python3 - <<'PYEOF'
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

API_BASE = "https://api.cloudflare.com/client/v4"
TOKEN = os.environ["CF_API_TOKEN"]
DOMAIN = os.environ["CF_DOMAIN"]
PROD_HOST = os.environ["PROD_HOST"]
STAG_HOST = os.environ["STAG_HOST"]
TOPOLOGY = os.environ["TOPOLOGY"]


def cf_request(method: str, path: str, payload=None):
    url = f"{API_BASE}{path}"
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(
        url,
        data=data,
        method=method,
        headers={
            "Authorization": f"Bearer {TOKEN}",
            "Content-Type": "application/json",
        },
    )
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            body = json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as exc:
        err_body = exc.read().decode("utf-8", errors="replace")
        raise RuntimeError(f"Cloudflare API {method} {path} failed ({exc.code}): {err_body}") from exc

    if not body.get("success", False):
        raise RuntimeError(f"Cloudflare API {method} {path} error: {body.get('errors')}")
    return body["result"]


def ensure_tunnel(account_id: str, name: str) -> str:
    q = urllib.parse.urlencode({"name": name, "is_deleted": "false"})
    existing = cf_request("GET", f"/accounts/{account_id}/cfd_tunnel?{q}")
    if existing:
        tunnel_id = existing[0]["id"]
        print(f"[INFO] Reusing existing tunnel '{name}' (id={tunnel_id})")
        return tunnel_id
    created = cf_request(
        "POST",
        f"/accounts/{account_id}/cfd_tunnel",
        {"name": name, "config_src": "cloudflare"},
    )
    tunnel_id = created["id"]
    print(f"[OK] Created tunnel '{name}' (id={tunnel_id})")
    return tunnel_id


def configure_tunnel(account_id: str, tunnel_id: str, rules: list):
    ingress = rules + [{"service": "http_status:404"}]
    cf_request(
        "PUT",
        f"/accounts/{account_id}/cfd_tunnel/{tunnel_id}/configurations",
        {"config": {"ingress": ingress}},
    )
    print(f"[OK] Updated ingress rules for tunnel {tunnel_id}")


def get_tunnel_token(account_id: str, tunnel_id: str) -> str:
    return cf_request("GET", f"/accounts/{account_id}/cfd_tunnel/{tunnel_id}/token")


def upsert_cname(zone_id: str, hostname: str, tunnel_id: str):
    target = f"{tunnel_id}.cfargotunnel.com"
    q = urllib.parse.urlencode({"type": "CNAME", "name": hostname})
    existing = cf_request("GET", f"/zones/{zone_id}/dns_records?{q}")
    payload = {
        "type": "CNAME",
        "name": hostname,
        "content": target,
        "proxied": True,
        "ttl": 1,
    }
    if existing:
        rec_id = existing[0]["id"]
        cf_request("PATCH", f"/zones/{zone_id}/dns_records/{rec_id}", payload)
        print(f"[OK] Updated DNS CNAME {hostname} -> {target} (proxied=true)")
    else:
        cf_request("POST", f"/zones/{zone_id}/dns_records", payload)
        print(f"[OK] Created DNS CNAME {hostname} -> {target} (proxied=true)")


zones = cf_request("GET", f"/zones?{urllib.parse.urlencode({'name': DOMAIN, 'status': 'active'})}")
if not zones:
    print(f"[ERROR] No active Cloudflare zone found for domain '{DOMAIN}'. Ensure NS points to Cloudflare.", file=sys.stderr)
    sys.exit(1)

zone_id = zones[0]["id"]
account_id = zones[0]["account"]["id"]
print(f"[INFO] Found active zone '{DOMAIN}' (zone_id={zone_id}, account_id={account_id})")

if TOPOLOGY == "single-vps":
    tunnel_id = ensure_tunnel(account_id, "zentrix-tunnel")
    configure_tunnel(
        account_id,
        tunnel_id,
        [
            {"hostname": PROD_HOST, "service": "http://ingress:8000"},
            {"hostname": STAG_HOST, "service": "http://host.docker.internal:8001"},
        ],
    )
    upsert_cname(zone_id, PROD_HOST, tunnel_id)
    upsert_cname(zone_id, STAG_HOST, tunnel_id)
    prod_token = get_tunnel_token(account_id, tunnel_id)
    print("\n=== Add to .env on your VPS (do NOT commit) ===")
    print(f"CLOUDFLARE_TUNNEL_TOKEN={prod_token}")
else:
    prod_tid = ensure_tunnel(account_id, "zentrix-prod")
    configure_tunnel(account_id, prod_tid, [{"hostname": PROD_HOST, "service": "http://ingress:8000"}])
    upsert_cname(zone_id, PROD_HOST, prod_tid)
    prod_token = get_tunnel_token(account_id, prod_tid)

    stag_tid = ensure_tunnel(account_id, "zentrix-staging")
    configure_tunnel(account_id, stag_tid, [{"hostname": STAG_HOST, "service": "http://ingress-staging:8001"}])
    upsert_cname(zone_id, STAG_HOST, stag_tid)
    stag_token = get_tunnel_token(account_id, stag_tid)

    print("\n=== Add to Production VPS .env (do NOT commit) ===")
    print(f"CLOUDFLARE_TUNNEL_TOKEN={prod_token}")
    print("\n=== Add to Staging VPS .env (do NOT commit) ===")
    print(f"CLOUDFLARE_TUNNEL_TOKEN_STAGING={stag_token}")
PYEOF
