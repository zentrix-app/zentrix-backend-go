#!/usr/bin/env python3
"""Runs the whole money flow on a throwaway local stack: real binaries, PostgreSQL, Redis and an Anvil chain.

    make test-e2e-full

broker tree and SSO -> R1/R2 -> trades, rounding, lost webhook, clawback -> settlement -> payout wallet -> withdrawal on chain
-> realtime settlement: the broker pays USDT on chain and its members may withdraw

The services sign in with the database roles of production, so a missing grant fails here first.

Needs Docker, Go, Foundry and the two other repositories next to this one; BROKER_DIR and CONTRACT_DIR point elsewhere.
It uses free ports and its own containers, so a running local stack is not touched. Takes about two minutes.
"""
import base64
import datetime
import json
import os
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BROKER_DIR = os.environ.get("BROKER_DIR", os.path.join(ROOT, "..", "zentrix-broker"))
CONTRACT_DIR = os.environ.get("CONTRACT_DIR", os.path.join(ROOT, "..", "zentrix-contract"))
FOUNDRY = os.path.expanduser("~/.foundry/bin")
CAST, ANVIL, FORGE = (shutil.which(t) or os.path.join(FOUNDRY, t) for t in ("cast", "anvil", "forge"))
E = tempfile.mkdtemp(prefix="zentrix-e2e-")
RUN = os.path.basename(E).lower().replace("_", "-")
PASSWORD = secrets.token_hex(16)
ROLES = {"DB_APP_PASSWORD": secrets.token_hex(16), "DB_BROKER_PASSWORD": secrets.token_hex(16), "DB_MONITOR_PASSWORD": secrets.token_hex(16)}


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


API_PORT, SVC_PORT, SIM_PORT, RPC_PORT, PG_PORT, REDIS_PORT = (free_port() for _ in range(6))
API, SVC, SIM, RPC = f"http://127.0.0.1:{API_PORT}", f"http://127.0.0.1:{SVC_PORT}", f"http://localhost:{SIM_PORT}", f"http://127.0.0.1:{RPC_PORT}"
T = "00000000-0000-0000-0000-000000005101"
REDIRECT = "http://localhost:3000/auth/sso/callback"
DB = {"DB_HOST": "127.0.0.1", "DB_PORT": str(PG_PORT), "DB_USER": "e2e", "DB_PASSWORD": PASSWORD, "DB_NAME": "e2e", "DB_SSLMODE": "disable"}
# Anvil's public development keys: vault admin, relayer, pauser
KEYS = ["0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80", "0x59c6995e998f97a5a0044966f0945389dc9e86dae88c7a8412f4603b6b78690d",
        "0x5de4111afa1a4b94908f83103eb1f1706367c2e68ca870fc3fb9a804cdab365a"]
BROKER_KEY, BROKER_WALLET = "0x7c852118294e51e653712a81e05800f419141751be58f605c371e15141b007a6", "0x90F79bf6EB2c4f870365E785982E1f101E93b906"
TREASURY = "0x976EA74026E726554dB657fA54763abd0C3a0aa9"
W2, W1 = "0x15d34AAf54267DB7D7c367839AAf71A00a2C6A65", "0x9965507D1a55bcC2695C58ba16FB37d819B0A4dc"
procs, results = [], []


def run(*cmd, **kw):
    done = subprocess.run(cmd, capture_output=True, text=True, **kw)
    if done.returncode:
        sys.exit(f"{' '.join(cmd[:4])} failed:\n{done.stdout[-1500:]}{done.stderr[-1500:]}")
    return done.stdout.strip()


def prepare():
    print("building and starting the throwaway stack...", flush=True)
    for directory, name in ((BROKER_DIR, "zentrix-broker"), (CONTRACT_DIR, "zentrix-contract")):
        if not os.path.isdir(directory):
            sys.exit(f"{name} not found at {directory}; set BROKER_DIR or CONTRACT_DIR")
    broker = os.path.join(BROKER_DIR, "backend")
    for cwd, package, binary in ((ROOT, "./cmd/server", "server"), (ROOT, "./cmd/migrate", "migrate"), (broker, "./cmd/server", "broker-svc"),
                                 (broker, "./cmd/broker-sim", "broker-sim"), (broker, "./cmd/vault-watchdog", "watchdog")):
        run("go", "build", "-o", f"{E}/{binary}", package, cwd=cwd)
    run(FORGE, "build", "--out", f"{E}/out", "--cache-path", f"{E}/cache", cwd=CONTRACT_DIR)
    run("openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", f"{E}/priv.pem")
    run("openssl", "rsa", "-pubout", "-in", f"{E}/priv.pem", "-out", f"{E}/pub.pem")
    run("docker", "run", "-d", "--rm", "--name", f"{RUN}-pg", "-e", "POSTGRES_USER=e2e", "-e", f"POSTGRES_PASSWORD={PASSWORD}", "-e", "POSTGRES_DB=e2e",
        "-p", f"127.0.0.1:{PG_PORT}:5432", "postgres:16-alpine")
    run("docker", "run", "-d", "--rm", "--name", f"{RUN}-redis", "-p", f"127.0.0.1:{REDIS_PORT}:6379", "redis:7-alpine", "redis-server", "--requirepass", PASSWORD)
    # Over TCP: the image first starts a temporary server that only listens on its socket
    for _ in range(60):
        if subprocess.run(["docker", "exec", f"{RUN}-pg", "pg_isready", "-h", "127.0.0.1", "-U", "e2e"], capture_output=True).returncode == 0:
            break
        time.sleep(0.5)
    run(f"{E}/migrate", env=os.environ | DB)
    for _ in range(2):  # every deploy runs it again
        run(os.path.join(ROOT, "scripts", "postgres", "apply-roles.sh"), f"{RUN}-pg", env=os.environ | ROLES)


def bytecode(contract):
    with open(f"{E}/out/{contract}.sol/{contract}.json") as f:
        return json.load(f)["bytecode"]["object"]


def check(name, ok, got=""):
    results.append(ok)
    print(("PASS " if ok else "FAIL ") + name + (f"  [{got}]" if got != "" else ""), flush=True)


def eq(name, got, want):
    check(name, got == want, got if got == want else f"got {got}, want {want}")


def start(name, cmd, env=None):
    log = open(f"{E}/{name}.log", "w")
    base = {"PATH": os.environ["PATH"], "HOME": os.environ["HOME"]}
    procs.append(subprocess.Popen(cmd, cwd=E, env=base | (env or {}), stdout=log, stderr=log))


def http(method, url, body=None, token=None):
    h = {"Content-Type": "application/json"}
    if token:
        h["Authorization"] = "Bearer " + token
    r = urllib.request.Request(url, method=method, headers=h, data=None if body is None else json.dumps(body).encode())
    try:
        with urllib.request.urlopen(r, timeout=60) as x:
            return x.status, json.loads(x.read() or b"{}")
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, {"raw": raw.decode()[:300]}


def sql(q):
    return subprocess.run(["docker", "exec", f"{RUN}-pg", "psql", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-U", "e2e", "-d", "e2e", "-c", q],
                          check=True, capture_output=True, text=True).stdout.strip()


def sql_as(user, q):
    """Runs q as a service would and returns the error, or an empty string."""
    done = subprocess.run(["docker", "exec", "-e", "PGPASSWORD", f"{RUN}-pg", "psql", "-X", "-At", "-h", "127.0.0.1", "-U", user, "-d", "e2e", "-c", q], capture_output=True,
                          text=True, env=os.environ | {"PGPASSWORD": ROLES[{"zentrix_app": "DB_APP_PASSWORD", "zentrix_broker": "DB_BROKER_PASSWORD", "zentrix_monitor": "DB_MONITOR_PASSWORD"}[user]]})
    return done.stderr.strip() if done.returncode else ""


def cast(*a):
    return subprocess.run([CAST, a[0], "--rpc-url", RPC, *a[1:]], check=True, capture_output=True, text=True).stdout.strip()


def send(key, *a):
    r = json.loads(cast("send", "--private-key", key, "--json", *a))
    assert r["status"] in ("0x1", "1"), r
    return r


def until(f, want, seconds=60):
    end = time.time() + seconds
    while True:
        got = f()
        if got == want or time.time() > end:
            return got
        time.sleep(0.5)


def up(url):
    for _ in range(80):
        try:
            urllib.request.urlopen(url, timeout=2).read()
            return
        except Exception:
            time.sleep(0.5)
    sys.exit(f"{url} did not start")


def main():
    start("anvil", [ANVIL, "--port", str(RPC_PORT), "--chain-id", "97", "--block-time", "1"])
    for _ in range(40):
        try:
            cast("block-number")
            break
        except subprocess.CalledProcessError:
            time.sleep(0.25)
    adr = [run(CAST, "wallet", "address", "--private-key", k) for k in KEYS]
    token = send(KEYS[0], "--create", bytecode("TestnetUSDT"))["contractAddress"]
    args = run(CAST, "abi-encode", "c(address,address,address,address,address,address,uint256,uint256,uint256,uint256)", token, adr[0], adr[1], adr[2],
               adr[0], adr[0], "50000", "150000", "200000000", "1000000000")
    vault = send(KEYS[0], "--create", bytecode("ZentrixRebateVault") + args[2:])["contractAddress"]
    send(KEYS[0], vault, "grantRole(bytes32,address)", run(CAST, "keccak", "FUNDER_ROLE"), adr[0])
    send(KEYS[0], token, "mint(address,uint256)", adr[0], "5000000000")
    send(KEYS[0], token, "mint(address,uint256)", BROKER_WALLET, "1000000000")
    send(KEYS[0], token, "approve(address,uint256)", vault, "5000000000")
    send(KEYS[0], vault, "fund(uint256)", "5000000000")

    hook, stmt, simtok, ledger = (secrets.token_hex(32) for _ in range(4))
    dek = base64.b64encode(secrets.token_bytes(32)).decode()
    app, broker = ({"DB_USER": u, "DB_PASSWORD": ROLES[k]} for u, k in (("zentrix_app", "DB_APP_PASSWORD"), ("zentrix_broker", "DB_BROKER_PASSWORD")))
    common = DB | {"APP_ENV": "local", "DATA_ENCRYPTION_KEY": dek, "AUTH_JWT_PUBLIC_KEY_FILE": f"{E}/pub.pem"}
    start("server", [f"{E}/server"], common | app | {
        "PORT": str(API_PORT), "AUTH_JWT_PRIVATE_KEY_FILE": f"{E}/priv.pem", "AUTH_JWT_KEY_ID": "zentrix-key", "REDIS_HOST": "127.0.0.1", "REDIS_PORT": str(REDIS_PORT),
        "REDIS_ADDRESS": f"127.0.0.1:{REDIS_PORT}", "REDIS_PASSWORD": PASSWORD, "REDIS_ENABLED": "true", "TENANT_ID": T, "BROKER_CODE": "sim", "BROKER_NAME": "Broker Simulator",
        "SSO_ISSUER": SIM, "SSO_CLIENT_ID": "zentrix-local", "AUTH_SSO_REDIRECT_URIS": REDIRECT, "CORS_ALLOWED_ORIGINS": '["http://localhost:3000"]',
        "CHAIN_MODE": "bsc", "BSC_RPC_URL": RPC, "CHAIN_ID": "97", "HOT_WALLET_PRIVATE_KEY": KEYS[1], "USDT_CONTRACT_ADDRESS": token, "VAULT_CONTRACT_ADDRESS": vault, "SETTLEMENT_TREASURY_ADDRESS": TREASURY,
        "USDT_DECIMALS": "6", "REQUIRED_CONFIRMATIONS": "15", "EMAIL_PROVIDER": "mock", "ALERT_FALLBACK_EMAIL": "ops@example.com", "PAYOUT_LEDGER_TOKEN": ledger})
    up(API + "/health")
    start("sim", [f"{E}/broker-sim"], {
        "SIM_ADDR": f"127.0.0.1:{SIM_PORT}", "SIM_ISSUER": SIM, "SIM_CLIENT_ID": "zentrix-local", "SIM_REDIRECT_URIS": REDIRECT, "SIM_STATE_FILE": f"{E}/state.json",
        "SIM_WEBHOOK_URL": SVC + "/api/v1/brokers/webhooks/sim", "SIM_WEBHOOK_SECRET": hook, "SIM_STATEMENT_TOKEN": stmt, "SIM_ADMIN_TOKEN": simtok,
        "SIM_BROKER_CODE": "sim", "SIM_INSECURE_LOGIN": "true"})
    up(SIM + "/health")
    start("svc", [f"{E}/broker-svc"], common | broker | {
        "PORT": str(SVC_PORT), "BROKER_WEBHOOK_SECRETS": f"sim:{T}:{hook}", "BROKER_STATEMENT_SOURCES": f"sim|{T}|{SIM}/statements|{stmt}", "BROKER_TEST_CODES": "sim"})
    up(SVC + "/health")
    start("watchdog", [f"{E}/watchdog"], {
        "WATCHDOG_RPC_URL": RPC, "WATCHDOG_VAULT": vault, "WATCHDOG_PAUSER_PRIVATE_KEY": KEYS[2], "WATCHDOG_STATE_FILE": f"{E}/wd.json", "WATCHDOG_POLL_SECONDS": "1",
        "WATCHDOG_LEDGER_URLS": API + "/api/v1/payouts/service/ledger", "WATCHDOG_LEDGER_TOKENS": ledger})

    print("\n# 1. broker tree and sign-in")
    run(f"{E}/broker-sim", "setup", "-dir", E, cwd=E)
    seed = open(f"{E}/.sim-seed.sql").read()
    sql(seed[seed.index("INSERT INTO admins"):])
    pw = [l.split("=", 1)[1].strip('"\n') for l in open(f"{E}/.sim.env") if l.startswith("SIM_ADMIN_PASSWORD")][0]
    eq("seed clients", http("POST", SIM + "/sim/seed", {}, simtok)[0], 200)
    tree = "SELECT string_agg(external_user_uuid||':'||role, ',' ORDER BY role, external_user_uuid) FROM tenant_users"
    eq("tree from webhooks", until(lambda: sql(tree), "sim-minh:F0,sim-lan:F1,sim-hung:F2,sim-mai:F2"), "sim-minh:F0,sim-lan:F1,sim-hung:F2,sim-mai:F2")
    tok, uid = {}, {}
    for c in ("sim-minh", "sim-lan", "sim-hung"):
        out = subprocess.run([f"{E}/broker-sim", "login", "-auth", API, "-redirect", REDIRECT, c], capture_output=True, text=True, cwd=E)
        data = json.loads(out.stdout)["data"] if out.returncode == 0 else {}
        tok[c] = data.get("access_token") or data.get("tokens", {}).get("access_token")
        uid[c] = sql(f"SELECT id FROM tenant_users WHERE external_user_uuid='{c}'")
        check(f"SSO sign-in {c}", bool(tok[c]), out.stderr.strip()[:200])
    s, r = http("POST", API + "/api/v1/auth/admin/login", {"email": "admin@sim.local", "password": pw})
    admin = (r.get("data") or {}).get("access_token")
    check("admin sign-in", bool(admin), s if admin else r)
    f0, f1, f2 = uid["sim-minh"], uid["sim-lan"], uid["sim-hung"]

    print("\n# 2. shares R1 70%, R2 40%")
    eq("F0 sets R1", http("POST", API + "/api/v1/wallet/agreements/r1", {"tenant_id": T, "f0_tenant_user_id": f0, "f1_tenant_user_id": f1, "rate": "70.00"}, tok["sim-minh"])[0] // 100, 2)
    eq("F1 sets R2", http("POST", API + "/api/v1/wallet/agreements/r2", {"tenant_id": T, "f1_tenant_user_id": f1, "rate": "40.00"}, tok["sim-lan"])[0] // 100, 2)
    s, _ = http("POST", API + "/api/v1/wallet/agreements/r1", {"tenant_id": T, "f0_tenant_user_id": f0, "f1_tenant_user_id": f1, "rate": "99.00"}, tok["sim-hung"])
    eq("F2 may not set R1", s, 403)
    time.sleep(2)

    print("\n# 3. trades: webhook, rounding, dropped webhook + clawback by statement")
    acc = sql("SELECT account_number FROM trading_accounts WHERE external_client_id='sim-hung'")
    trade = lambda lots, per, **k: http("POST", SIM + "/sim/trades", {"account_number": acc, "count": 1, "lots": lots, "rebate_per_lot": per, "symbol": "EURUSD"} | k, simtok)
    split = lambda amt, typ="TRADE": sql(f"SELECT string_agg(c.role||'='||c.commission_amount, ' ' ORDER BY c.role) FROM transactions x JOIN commission_transactions c ON c.transaction_id=x.id WHERE x.rebate_usd={amt} AND x.type='{typ}'")
    trade("50.00", "8")
    eq("400.00 USD split 120/168/112", until(lambda: split(400), "F0=120.000000 F1=168.000000 F2=112.000000", 20), "F0=120.000000 F1=168.000000 F2=112.000000")
    trade("1.00", "1.000001")
    eq("1.000001 USD: floor, remainder upwards", until(lambda: split("1.000001"), "F0=0.300001 F1=0.420000 F2=0.280000", 20), "F0=0.300001 F1=0.420000 F2=0.280000")
    trade("10.00", "8", drop_webhook=True)
    time.sleep(3)
    eq("dropped webhook is not booked yet", split(80), "")
    ticket = sql("SELECT external_transaction_id FROM transactions WHERE rebate_usd=400 AND type='TRADE'")
    s, r = http("POST", SIM + "/sim/clawbacks", {"ticket": ticket, "amount": "100"}, simtok)
    eq("simulator records a clawback of 100", s // 100, 2)
    today = datetime.datetime.now(datetime.timezone.utc).date()
    s, r = http("POST", f"{SVC}/api/v1/brokers/sim/statements/pull?date={today}", {}, admin)
    check("admin pulls the statement (admin token accepted by broker-svc)", s == 200, s if s == 200 else r)
    eq("statement makes up for the dropped webhook", until(lambda: split(80), "F0=24.000000 F1=33.600000 F2=22.400000", 20), "F0=24.000000 F1=33.600000 F2=22.400000")
    n = lambda: sql("SELECT count(*) FROM transactions")
    eq("clawback booked, no trade twice", until(n, "4", 20), "4")
    bal = lambda u: sql(f"SELECT available_balance||'/'||held_balance||'/'||pending_balance FROM wallet_accounts WHERE tenant_user_id='{u}'")
    eq("held after clawback F0", bal(f0), "0.000000/114.300001/0.000000")
    eq("held after clawback F1", bal(f1), "0.000000/160.020000/0.000000")
    eq("held after clawback F2", bal(f2), "0.000000/106.680000/0.000000")
    http("POST", f"{SVC}/api/v1/brokers/sim/statements/pull?date={today}", {}, admin)
    time.sleep(3)
    eq("same statement again changes nothing", n() + " " + bal(f2), "4 0.000000/106.680000/0.000000")

    print("\n# 4. settlement")
    W = API + "/api/v1/wallet"
    yesterday = str(today - datetime.timedelta(days=1))
    s, r = http("POST", W + "/settlements", {"tenant_id": T, "cutoff_date": yesterday, "note": ""}, admin)
    eq("today's trades cannot be settled yet", s, 422)
    sql("UPDATE transactions SET close_time = close_time - INTERVAL '1 day'")  # stands for one day passing
    s, r = http("POST", W + "/settlements", {"tenant_id": T, "cutoff_date": yesterday, "note": ""}, tok["sim-minh"])
    eq("a member may not settle", s, 403)
    s, r = http("POST", W + "/settlements", {"tenant_id": T, "cutoff_date": yesterday, "note": "e2e"}, admin)
    st = r.get("data") or {}
    sid = st.get("id")
    eq("expected = 400 + 1.000001 + 80 - 100", sql(f"SELECT SUM(CASE WHEN type='TRADE' THEN rebate_usd ELSE -ABS(rebate_usd) END) FROM transactions WHERE settlement_id='{sid}'"), "381.000001")
    pay = lambda amt, ref, over=False: http("POST", f"{W}/settlements/{sid}/payments", {"amount_usd": amt, "reference": ref, "paid_at": str(today), "note": "", "allow_overpaid": over}, admin)
    eq("partial payment", pay("200.00", "BANK-1")[0], 200)
    eq("same bank reference refused", pay("10.00", "BANK-1")[0], 409)
    eq("underpaid settlement is not released", http("POST", f"{W}/settlements/{sid}/release", {}, admin)[0], 409)
    eq("one cent more than owed (181.000001, rounded up to 181.01) needs a flag", pay("181.02", "BANK-2")[0], 422)
    eq("rest of the payment", pay("181.01", "BANK-2")[0], 200)
    eq("payment alone releases nothing", bal(f2), "0.000000/106.680000/0.000000")
    eq("release", http("POST", f"{W}/settlements/{sid}/release", {}, admin)[0], 200)
    eq("available F0", bal(f0), "114.300001/0.000000/0.000000")
    eq("available F1", bal(f1), "160.020000/0.000000/0.000000")
    eq("available F2", bal(f2), "106.680000/0.000000/0.000000")
    eq("release twice", http("POST", f"{W}/settlements/{sid}/release", {}, admin)[0], 409)

    print("\n# 5. payout wallet and withdrawal on chain")

    def wallet(c, u, address):
        s, r = http("POST", W + "/payout-wallets", {"tenant_id": T, "tenant_user_id": u, "wallet_address": address}, tok[c])
        d = r.get("data") or {}
        wid, otp = (d.get("wallet") or {}).get("id"), d.get("otp_code")
        verify = lambda code: http("POST", W + "/payout-wallets/verify-otp", {"tenant_id": T, "tenant_user_id": u, "user_wallet_id": wid, "otp_code": code}, tok[c])[0]
        wrong = "000000" if otp != "000000" else "111111"
        check(f"{c}: wrong code refused", verify(wrong) >= 400)
        eq(f"{c}: right code", verify(otp), 200)
        return wid

    def withdraw(c, u, wid, address, amount, key):
        return http("POST", W + "/withdrawals/request", {"tenant_id": T, "tenant_user_id": u, "user_wallet_id": wid, "wallet_address": address, "amount": amount, "idempotency_key": key}, tok[c])

    usdt = lambda a: cast("call", token, "balanceOf(address)(uint256)", a).split()[0]
    status = lambda i: sql(f"SELECT status FROM withdrawals WHERE id='{i}'")
    w2 = wallet("sim-hung", f2, W2)
    s, r = withdraw("sim-hung", f2, w2, W2, "500.000000", "over")
    check("more than the balance refused", s >= 400, s)
    s, r = withdraw("sim-hung", f2, w2, W2, "50.000000", "wd-1")
    d = r.get("data") or {}
    w = d.get("id") or (d.get("withdrawal") or {}).get("id")
    check("F2 asks for 50 USDT", bool(w), s if w else r)
    withdraw("sim-hung", f2, w2, W2, "50.000000", "wd-1")
    eq("same request twice is one withdrawal", sql(f"SELECT count(*) FROM withdrawals WHERE tenant_user_id='{f2}'"), "1")
    eq("F2 confirmed after 15 blocks", until(lambda: status(w), "CONFIRMED", 120), "CONFIRMED")
    eq("F2 receives 49.80 USDT", usdt(W2), "49800000")
    eq("F2 balance", bal(f2), "56.680000/0.000000/0.000000")
    w1 = wallet("sim-lan", f1, W1)
    s, r = withdraw("sim-lan", f1, w1, W1, "120.000000", "wd-2")
    d = r.get("data") or {}
    w = d.get("id") or (d.get("withdrawal") or {}).get("id")
    eq("120 USDT waits for an admin", status(w) if w else str(r), "PENDING_APPROVAL")
    time.sleep(3)
    eq("nothing on chain before the approval", usdt(W1), "0")
    eq("admin approves", http("POST", f"{W}/withdrawals/{w}/approve", {}, admin)[0], 200)
    eq("F1 confirmed", until(lambda: status(w), "CONFIRMED", 120), "CONFIRMED")
    eq("F1 receives 119.80 USDT", usdt(W1), "119800000")

    print("\n# 6. realtime settlement paid on chain")
    credit = "0.009999"  # 381.01 was paid for 381.000001
    deposits = lambda: sql("SELECT string_agg(remaining_usd::text, ',' ORDER BY received_at) FROM broker_deposits")
    eq("only a super admin sets the rule", http("PUT", f"{W}/settlement-rules/{T}", {"mode": "REALTIME"}, tok["sim-minh"])[0], 403)
    eq("rule", http("PUT", f"{W}/settlement-rules/{T}", {"mode": "REALTIME"}, admin)[0], 200)
    trade("10.00", "9")
    trade("10.00", "7")
    eq("two trades of 90 and 70 held", until(lambda: bal(f2), "56.680000/44.800000/0.000000", 20), "56.680000/44.800000/0.000000")
    paid = send(BROKER_KEY, token, "transfer(address,uint256)", TREASURY, "100000000")["transactionHash"]
    eq("transfer read after 15 blocks", until(deposits, "100.000000", 60), "100.000000")
    time.sleep(11)
    eq("money of an unknown wallet releases nothing", bal(f2), "56.680000/44.800000/0.000000")
    eq("wallet registered", http("POST", W + "/broker-wallets", {"tenant_id": T, "address": BROKER_WALLET, "label": "e2e"}, admin)[0], 201)
    eq("100 covers the older trade only: F2 +25.20", until(lambda: bal(f2), "81.880000/19.600000/0.000000", 40), "81.880000/19.600000/0.000000")
    eq("rest of the money waits", deposits(), "10.009999")
    send(BROKER_KEY, token, "transfer(address,uint256)", TREASURY, "59990001")
    eq("second transfer, less the old credit, covers the rest", until(lambda: bal(f2), "101.480000/0.000000/0.000000", 60), "101.480000/0.000000/0.000000")
    eq("no money lost or made", deposits(), "0.000000,0.000000")
    eq("settlements", sql("SELECT string_agg(source||' '||status||' '||settled_usd||' '||carried_usd, ', ' ORDER BY created_at) FROM broker_settlements"),
       f"MANUAL RELEASED 381.000001 0.000000, REALTIME RELEASED 90.000000 {credit}, REALTIME RELEASED 70.000000 0.000000")
    eq("the transfer cannot be typed in as well", sql(f"SELECT count(*) FROM broker_settlement_payments WHERE LOWER(reference)='{paid}' AND deposit_id IS NOT NULL"), "2")
    s, r = withdraw("sim-hung", f2, w2, W2, "40.000000", "wd-3")
    d = r.get("data") or {}
    w = d.get("id") or (d.get("withdrawal") or {}).get("id")
    check("F2 asks for the new money", bool(w), s if w else r)
    eq("F2 confirmed", until(lambda: status(w), "CONFIRMED", 120), "CONFIRMED")

    print("\n# 7. submitted statement and deleting a test client")
    day = str(today - datetime.timedelta(days=3))
    s, r = http("GET", f"{SIM}/sim/statements?date={day}", token=simtok)
    s, r = http("POST", f"{SVC}/api/v1/brokers/sim/submissions", r, admin)
    sub = (r.get("data") or {}).get("id")
    check("statement handed in", bool(sub), s if sub else r)
    eq("waiting statements are listed", http("GET", f"{SVC}/api/v1/brokers/sim/submissions", token=admin)[0], 200)
    eq("super admin approves it", http("POST", f"{SVC}/api/v1/brokers/submissions/{sub}/approve", {}, admin)[0], 200)
    before = (n(), bal(f0), bal(f1))
    http("POST", SIM + "/sim/clients", {"client_id": "sim-temp", "email": "sim-temp@example.com", "name": "Temp", "tier": "F2", "parent_client_id": "sim-lan", "open_account": "USD"}, simtok)
    for _ in range(40):
        acc = sql("SELECT account_number FROM trading_accounts WHERE external_client_id='sim-temp'")
        if acc:
            break
        time.sleep(0.5)
    trade("2.00", "8")
    eq("trade of the test client is booked", until(n, "7", 20), "7")
    eq("client who withdrew cannot be deleted", http("DELETE", SIM + "/sim/clients/sim-hung", token=simtok)[0], 409)
    eq("test client is deleted", http("DELETE", SIM + "/sim/clients/sim-temp", token=simtok)[0], 200)
    eq("his trade and every share of it are gone", (n(), bal(f0), bal(f1)), before)

    print("\n# 8. database roles")
    denied = lambda user, q: check(f"{user} may not: {q[:70]}", "permission denied" in sql_as(user, q) or "must be owner" in sql_as(user, q), sql_as(user, q) or "allowed")
    denied("zentrix_app", "CREATE TABLE x (id int)")
    denied("zentrix_app", "DROP TABLE wallet_ledgers")
    denied("zentrix_app", "TRUNCATE wallet_ledgers")
    denied("zentrix_app", "DELETE FROM admin_audit_logs")
    denied("zentrix_app", "DELETE FROM schema_migrations")
    denied("zentrix_broker", "SELECT password_hash FROM admins")
    denied("zentrix_broker", "UPDATE admins SET role='SUPER_ADMIN'")
    denied("zentrix_broker", "UPDATE wallet_accounts SET available_balance=1000000")
    denied("zentrix_broker", "INSERT INTO withdrawals DEFAULT VALUES")
    denied("zentrix_monitor", "SELECT email FROM users")
    eq("zentrix_monitor reads statistics", sql_as("zentrix_monitor", "SELECT count(*) FROM pg_stat_activity"), "")

    print("\n# 9. invariants")
    eq("vault paid exactly 210 USDT", cast("call", vault, "availableToAllocate()(uint256)").split()[0], "4790000000")
    time.sleep(6)
    eq("watchdog finds all payouts, vault not paused", cast("call", vault, "paused()(bool)"), "false")
    eq("paid in = balances + withdrawn", sql("SELECT (SELECT SUM(available_balance+held_balance+pending_balance) FROM wallet_accounts) + (SELECT SUM(amount) FROM withdrawals WHERE status='CONFIRMED') = 541.000001"), "t")
    eq("no stuck outbox message", until(lambda: sql("SELECT count(*) FROM outbox_messages WHERE status<>'PUBLISHED'"), "0", 20), "0")
    bad = subprocess.run("grep -hE '\"level\":\"(ERROR|FATAL)\"|\\bERROR\\b|panic' server.log svc.log | cut -c1-300", shell=True, cwd=E, capture_output=True, text=True).stdout.strip()
    eq("no error in the logs", bad, "")


def stop():
    for p in reversed(procs):
        p.terminate()
    for p in procs:
        try:
            p.wait(10)
        except subprocess.TimeoutExpired:
            p.kill()
    subprocess.run(["docker", "rm", "-f", "-v", f"{RUN}-pg", f"{RUN}-redis"], capture_output=True)


if __name__ == "__main__":
    finished = False
    try:
        prepare()
        main()
        finished = True
    finally:
        stop()
        failed = len(results) - sum(results)
        print(f"\n{sum(results)} passed, {failed} failed" + ("" if finished else ", stopped early"))
        if finished and not failed:
            shutil.rmtree(E)
        else:
            print(f"logs: {E}")
    sys.exit(1 if failed else 0)
