# Cloudflare Tunnel Setup Guide for OpenDeploy

This guide explains how to configure Cloudflare API Tokens and deploy tunnels through OpenDeploy using Cloudflare's modern API and token permissions.

---

## 1. Creating a Cloudflare API Token

Cloudflare has deprecated Global API Keys in favor of scoped API Tokens.

1. Navigate to: **[Cloudflare Dashboard &rarr; API Tokens](https://dash.cloudflare.com/profile/api-tokens)**
2. Click **Create Token**.
3. Under **Create Custom Token** (at the bottom), click **Get started**.
4. Set a descriptive name (e.g., `OpenDeploy-Tunnel-Manager`).
5. Under **Permissions**, you need permissions from **BOTH** the `Account` and `Zone` dropdowns:

> **Important:** In Cloudflare's dropdown, the first selector specifies the category (**Account** or **Zone**). Tunnels and account listings belong to the **Account** category.

| Category (1st Dropdown) | Permission (2nd Dropdown) | Level (3rd Dropdown) | Why It Is Needed |
|---|---|---|---|
| **Account** | **Cloudflare Tunnel** | **Edit** | Create, configure, and run tunnels |
| **Account** | **Account Settings** | **Read** | List Cloudflare accounts (`GET /accounts`) |
| **Zone** | **DNS** | **Edit** | Create CNAME DNS records for tunnel routes |
| **Zone** | **Zone** | **Read** | List zones/domains (`GET /zones`) |

6. Under **Account Resources**:
   - Set to **Include** &rarr; **All accounts** (or your specific account).
7. Under **Zone Resources**:
   - Set to **Include** &rarr; **All zones** (or your target domain zone).
8. (Optional) Set **Client IP Address Filtering** or **TTL** if desired.
9. Click **Continue to summary**, review permissions, and click **Create Token**.
10. Copy your token (format: `cfat_...`).

---

## 2. Configuring OpenDeploy

1. Open the OpenDeploy dashboard:
   - `http://webel.local/tunnel/dashboard` or `http://<device-ip>/tunnel/dashboard`
2. If prompted, paste the Cloudflare API Token.
3. OpenDeploy validates the token using `/user/tokens/verify`, lists your accounts, and allows you to create or connect tunnels.

---

## 3. Tunnel Architecture & Remote Configuration

- OpenDeploy uses `config_src: "cloudflare"` for remotely managed tunnels.
- When creating a tunnel:
  1. The API creates the tunnel record via `POST /accounts/{account_id}/cfd_tunnel`.
  2. The runner token is fetched via `GET /accounts/{account_id}/cfd_tunnel/{tunnel_id}/token`.
  3. DNS CNAME records (`<subdomain>.<domain> -> <tunnel_id>.cfargotunnel.com`) are configured via `POST /zones/{zone_id}/dns_records`.
  4. The local `cloudflared` daemon connects to the Cloudflare edge network and routes traffic directly to OpenDeploy's internal reverse proxy.
