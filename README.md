# Core-X for JMS

<div dir="rtl" lang="ar">

**[افتح الدليل العربي المصوّر](README.ar.md)**

خطوات تشغيل نسخة التجربة على Windows، وإضافة الأجهزة، وقراءة خريطة الشبكة.

</div>

Self-hosted network monitoring and device operations for local ISPs and network operators. Core-X combines discovery, inventory, topology, traffic, alerts, and maintenance in one web interface. The current source is **2.0.2 REV28**.

Core-X identifies devices running **OpenWrt/LuCI**, **Realtek SDK**, **DD-WRT**, **Ubiquiti airOS (UBNT)**, and **MikroTik RouterOS**. It can also monitor other devices that respond to a configured reachability check (ping, TCP, or HTTP/S).

- **Inventory and topology:** assign device roles, tags and sites; link upstream and downstream devices across sites; distinguish confirmed outages from devices that could be affected.
- **Monitoring and notifications:** track reachability, investigate incidents, and deliver alerts through the in-app inbox or Telegram. For managed MikroTik devices, enable interface traffic monitoring via the RouterOS API. The delivery queue exposes results and retries.
- **Device operations:** reboot compatible devices across all five families. Available maintenance actions depend on the model, firmware, and management services enabled on the device. Reboot schedules target devices that belong to every selected group.
- **Recovery:** encrypted backup and restore, with automatic application restart after a confirmed restore.

Core-X is built with Go, React, TypeScript, and SQLite. The full application targets **Windows x64**. The separate JMS license service runs on Windows or Linux. Npcap is used for Windows packet-capture discovery; it is not required to start Core-X.

## Screenshots

Core-X **2.0.2 REV28** running with a sample ISP network.

### Sign in

Use a Core-X account to open the network operations console.

![Core-X sign-in page with username and password fields](docs/screenshots/sign-in.webp)

### Dashboard

Review core device reachability, open incidents, and operations in one view.

![Core-X dashboard showing device health, incidents, and the Operations Control Center](docs/screenshots/dashboard.webp)

### Managed devices

Check firmware, site, role, and monitoring status for each device in the inventory.

![Core-X managed device inventory showing firmware, site, role, and status](docs/screenshots/managed-devices.webp)

### Network map

Follow upstream and downstream links across sites and locate offline devices.

![Core-X network map showing three sites and a disconnected device marked offline](docs/screenshots/network-map.webp)

## Build and try it from source

Install **Go 1.27.4**, the **Node.js 22.23.5** version in [`frontend-v2/.nvmrc`](frontend-v2/.nvmrc), and **PowerShell 7**. In PowerShell:

```powershell
git clone https://github.com/mando2022/jms-core-x.git
cd jms-core-x
pwsh -NoProfile -File .\scripts\Build-CoreX-QA.ps1
```

Extract the complete `release/CoreX-JMS-REV28-Windows-x64-QA-ONLY.zip`, run `START-CORE-X-QA.cmd`, then open <http://127.0.0.1:8585> on that Windows PC and create an administrator. This package is for local source testing. It listens only on loopback, uses a separate QA data directory, and starts with announcement discovery disabled.

## Build the licensed Windows distribution

Run this separately with the JMS issuer's actual HTTPS address and the matching **public** Ed25519 verification key:

```powershell
$IssuerUrl = Read-Host 'JMS issuer HTTPS base URL'
$PublicKey = (Get-Content -Raw -LiteralPath 'C:\CoreX-License\keys\license_signing_public.key').Trim()
.\scripts\Build-CoreX-Public.ps1 -LicenseServerUrl $IssuerUrl -LicensePublicKey $PublicKey
```

Once activated, the official distribution provides **six calendar months free** starting at the first successful online activation. After expiry, a JMS activation code is required for monitoring and device operations. Administrators can still read and back up existing data. The private signing key stays on the issuer. See the [release guide](scripts/README-RELEASE.md) and [issuer operations](COREX_FIX7_LICENSE_SERVER_DEPLOYMENT.md).

## Build verification and development

[GitHub Actions](.github/workflows/windows-build.yml) checks the public source on
Windows. It runs Go vet, builds the TypeScript frontend and both executables,
and packages the local QA client. From the repository root on Windows:

```powershell
go vet ./cmd/... ./internal/...
npm --prefix frontend-v2 ci
npm --prefix frontend-v2 run build
```

The public tree contains the application and build tooling. JMS maintains the
device fixtures, integration tests and operational test data separately.

For layout and frontend development, see [frontend-v2/README.md](frontend-v2/README.md). To configure geographic map tiles, see [GEO_TILE_DEPLOYMENT.md](GEO_TILE_DEPLOYMENT.md).

Project by **Abo Jaser · JMS**. This repository contains source code; third-party license notices are in [scripts/THIRD-PARTY-NOTICES.txt](scripts/THIRD-PARTY-NOTICES.txt).
