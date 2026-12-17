# FluxGate GCP Deployment Guide (Full Stack with Kafka)

This guide deploys the complete FluxGate stack on a single Google Compute Engine (GCE) VM using Docker Compose:

- **Caddy 2.8**: Reverse proxy on ports `80/443`, zero-buffering SSE streaming, bare-IP HTTP out of the box, 1-line upgrade to automatic Let's Encrypt HTTPS when a domain is added.
- **FluxGate Server (Go)**: API gateway + control plane + Kafka billing producer/consumer (`mode=production`, `role=all`).
- **FluxGate Web (Next.js 15)**: Standalone observability & admin console served on the same origin via Caddy.
- **MySQL 8.0 + Redis 7 + Apache Kafka 3.8 (KRaft)**: Bound strictly to the internal Docker bridge network (`fluxgate-net`), never exposed to the public internet.

---

## Phase 1: GCP Account, Credits & Budget Alert

1. **Activate GCP Free Trial (\$300 / 90-day credit)**
   - Open: https://cloud.google.com/free
   - Click **Start free** and sign in with your Google account.
   - Select Country/Region and bind a Visa/Mastercard credit card for identity verification (Google will not auto-charge after the trial expires unless you manually upgrade to a paid billing account).
2. **Confirm Credit Status**
   - Open Billing Console: https://console.cloud.google.com/billing
   - Check **Overview / Credits** to confirm your \$300 trial credit is active.
3. **Create a Project (Optional)**
   - At the top project selector in https://console.cloud.google.com/, either use the default `My First Project` or create a dedicated project such as `fluxgate-prod`.
4. **Set Budget Alerts (Recommended)**
   - Open: https://console.cloud.google.com/billing/budgets
   - Create a budget (e.g., \$150/month) with email alerts at 50%, 90%, and 100% so runaway usage is caught early.

---

## Phase 2: Create the GCE Virtual Machine

Open Compute Engine VM creation directly:
- **VM Instances**: https://console.cloud.google.com/compute/instances
- **Create Instance**: https://console.cloud.google.com/compute/instancesAdd

*(First time opening Compute Engine takes 1–2 minutes while GCP enables the Compute Engine API.)*

Configure the instance with these exact settings:

| Section | Field | Recommended Value | Why |
| :--- | :--- | :--- | :--- |
| **Basics** | Name | `fluxgate-vm` | Any lowercase name |
| **Basics** | Region | `asia-northeast1` (Tokyo) or `asia-southeast1` (Singapore) or `us-west1` (Oregon) | **Do NOT pick `asia-east2` (Hong Kong)** — OpenAI/Anthropic/Gemini block HK IPs |
| **Basics** | Zone | Any (e.g. `asia-northeast1-a`) | Default is fine |
| **Machine configuration** | Series | **E2** | Best cost/performance for credits |
| **Machine configuration** | Machine type | **`e2-standard-2` (2 vCPU, 8 GB RAM)** | Comfortably runs MySQL 8 + Kafka KRaft + Redis + Go + Next.js + Docker builds (~$50/mo) |
| **OS and storage** | OS / Version | **Ubuntu 24.04 LTS** (`x86/64`, Minimal or Standard) | Official Docker apt repo support |
| **OS and storage** | Boot disk type & size | **Balanced persistent disk (`pd-balanced`), 50 GB** | Room for Docker images, MySQL data, Kafka 7-day logs, and 4 GB Swap |
| **Networking** | Firewall | Check **Allow HTTP traffic** and **Allow HTTPS traffic** | Opens TCP `80` and `443` (port `22` is open by default) |
| **Networking → Network interfaces → External IPv4** | External IP | Click **Reserve static external IP address** (name: `fluxgate-ip`) | Prevents your IP from changing across VM reboots |

Click **Create** and wait ~60 seconds for the VM status to turn green. Note down the **External IP** (e.g. `34.x.x.x`).

> **Security check**: Do NOT open ports `3306`, `6379`, `9092`, `8080`, or `3000` in GCP Firewall ([Firewall Console](https://console.cloud.google.com/networking/firewalls/list)). All traffic enters via Caddy on `80/443`.

---

## Phase 3: Initialize the Ubuntu Server

In the [VM Instances list](https://console.cloud.google.com/compute/instances), click the **SSH** button on the right side of `fluxgate-vm` to open the browser SSH terminal (or connect from local terminal via `gcloud compute ssh`).

Run the following setup commands on the VM:

### 1. Add 4 GB Swap (Memory Safety Net)

```bash
sudo fallocate -l 4G /swapfile
sudo chmod 600 /swapfile
sudo mkswap /swapfile
sudo swapon /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
free -h
```

### 2. Install Docker Engine & Docker Compose v2

```bash
sudo apt-get update
sudo apt-get install -y ca-certificates curl gnupg git openssl

sudo install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/ubuntu/gpg | sudo gpg --dearmor -o /etc/apt/keyrings/docker.gpg
sudo chmod a+r /etc/apt/keyrings/docker.gpg

echo \
  "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu \
  $(. /etc/os-release && echo "$VERSION_CODENAME") stable" | \
  sudo tee /etc/apt/sources.list.d/docker.list > /dev/null

sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin

sudo usermod -aG docker "$USER"
newgrp docker

docker --version
docker compose version
```

### 3. Prepare Deployment Directory

```bash
sudo mkdir -p /opt/fluxgate
sudo chown -R "$USER:$USER" /opt/fluxgate
```

---

## Phase 4: Deploy FluxGate (Full Stack with Kafka)

### 1. Push Code from Local Machine to a Private Git Repository

On your local Windows machine (`d:\antigravity-data\learn\FluxGate`), commit your changes and push to a **private** GitHub/GitLab repository. (Do not commit `.env.prod` — it is already ignored by `.gitignore`.)

### 2. Clone on the GCP VM

Use an SSH Deploy Key (recommended, also reusable later for CI/CD) or a fine-grained Personal Access Token:

```bash
# Optional: generate a read-only SSH deploy key for GitHub
ssh-keygen -t ed25519 -C "fluxgate-gcp-vm" -f ~/.ssh/id_ed25519 -N ""
cat ~/.ssh/id_ed25519.pub
# Add this public key to GitHub Repo -> Settings -> Deploy keys (Read-only)

git clone git@github.com:<YOUR_USER>/<YOUR_REPO>.git /opt/fluxgate
cd /opt/fluxgate
```

### 3. Auto-Generate Production Secrets

```bash
cd /opt/fluxgate
bash deployments/init-prod-env.sh
```

This creates `deployments/.env.prod` (`chmod 600`) with cryptographically random passwords, JWT secret, and 64-character hex AES key (`FLUXGATE_CHANNEL_AES_KEY_HEX`).

> **CRITICAL**: Back up `FLUXGATE_ADMIN_PASSWORD` and `FLUXGATE_CHANNEL_AES_KEY_HEX` in a password manager. Never regenerate `FLUXGATE_CHANNEL_AES_KEY_HEX` after adding channels/credentials to MySQL, or existing encrypted API keys will become undecryptable.

### 4. Build and Launch All Containers

```bash
cd /opt/fluxgate
docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml up -d --build
```

First build takes ~2–4 minutes (Go binary + Next.js standalone build + pulling MySQL/Redis/Kafka/Caddy images).

Watch startup progress:

```bash
docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml ps
docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml logs -f fluxgate kafka
```

All core services (`mysql`, `redis`, `kafka`, `fluxgate`, `web`, `caddy`) should show `Up (healthy)` (and `kafka-init` should show `Exited (0)`).

---

## Phase 5: End-to-End Verification (Including Kafka Billing Pipeline)

Replace `<VM_EXTERNAL_IP>` with your GCE static external IP.

### 1. Gateway Health & Readiness

```bash
curl -s http://<VM_EXTERNAL_IP>/healthz
curl -s http://<VM_EXTERNAL_IP>/readyz
```

Confirm `"mode": "production"` and `"kafka_enabled": true` in `/healthz`, and `"status": "ready"` in `/readyz`.

### 2. Verify Kafka Topic & Billing Consumer Group

On the VM:

```bash
# Confirm 4-partition billing topic exists
docker exec fluxgate-kafka /opt/kafka/bin/kafka-topics.sh \
  --bootstrap-server kafka:9092 \
  --describe --topic fluxgate.usage.events

# Confirm FluxGate consumer group is active and subscribed
docker exec fluxgate-kafka /opt/kafka/bin/kafka-consumer-groups.sh \
  --bootstrap-server kafka:9092 \
  --describe --group fluxgate-billing-workers
```

### 3. Open the Web Console

Visit `http://<VM_EXTERNAL_IP>/login` in your browser and sign in with `admin` and the generated `FLUXGATE_ADMIN_PASSWORD`.

### 4. Optional: Zero-Cost Smoke Test with Built-in Mock Upstream

To test streaming SSE, quota deduction, Kafka consumption, and MySQL ledger persistence before configuring real LLM keys:

```bash
# Start optional mock-upstream inside the internal Docker network
docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml --profile demo up -d mock-upstream
```

Then in the Web Console:
1. Create a channel with `provider_type=openai`, `base_url=http://mock-upstream:19090`, `api_key=sk-mock`, model `gpt-4o`.
2. Create an API key under Default Workspace and send a streaming request in **Playground**.
3. Check **Logs** & **Tenants** (ledger balance) — seeing the usage row appear confirms the full `Go Gateway → Redis Lua Quota → SSE Stream → Kafka Producer → Kafka Broker → Kafka Consumer → MySQL` pipeline works end-to-end.
4. When done testing, stop the mock service: `docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml stop mock-upstream && docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml rm -f mock-upstream`.

---

## Phase 6: Future Upgrades (Domain HTTPS & CI/CD)

### Adding a Domain Later (Automatic HTTPS in 30 Seconds)

1. Point an `A` DNS record (`gw.yourdomain.com`) to `<VM_EXTERNAL_IP>`.
2. Edit `deployments/.env.prod` on the VM and change:
   ```env
   SITE_ADDRESS=gw.yourdomain.com
   ```
3. Reload Caddy:
   ```bash
   docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml up -d caddy
   ```
   Caddy automatically provisions and renews Let's Encrypt TLS certificates and redirects HTTP to HTTPS.

### CI/CD Readiness

`deployments/docker-compose.prod.yml` already reads `FLUXGATE_IMAGE` and `FLUXGATE_WEB_IMAGE` from `.env.prod`. When you add GitHub Actions later, the workflow only needs to:
1. Build & push `fluxgate-server` and `fluxgate-web` images to GitHub Container Registry (GHCR) or GCP Artifact Registry.
2. SSH into the VM and run `docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml pull fluxgate web && docker compose --env-file deployments/.env.prod -f deployments/docker-compose.prod.yml up -d --no-deps fluxgate web`.
