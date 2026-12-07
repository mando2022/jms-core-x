# Core-X REV28 — JMS License Server Deployment

## 1. Build the server

From the repository root on the protected JMS server or build host, with Go 1.27.4:

```powershell
go build -buildvcs=false -trimpath -o corex-license-server.exe ./cmd/corex-license-server
```

Do **not** deploy the signing private key to customer Core-X hosts.

## 2. Generate signing keys once

```powershell
.\corex-license-server.exe keygen `
  --private C:\CoreX-License\keys\license_signing_private.key `
  --public  C:\CoreX-License\keys\license_signing_public.key
```

Back up the private key offline. Loss of this key prevents issuance of tokens compatible with deployed clients; disclosure of this key compromises the licensing trust root.

## 3. Run the service

Recommended production design: the license service listens on loopback and a hardened reverse proxy exposes a normal HTTPS hostname with a publicly trusted certificate.

```powershell
.\corex-license-server.exe serve `
  --db C:\CoreX-License\data\license-server.db `
  --private-key C:\CoreX-License\keys\license_signing_private.key `
  --listen 127.0.0.1:9443
```

Reverse proxy example target: `http://127.0.0.1:9443`

Set the Windows client to the real JMS issuer HTTPS base URL.

Configure the reverse proxy to pass `X-Forwarded-For` (or `X-Real-IP`). The License Server accepts these headers only when its immediate peer is loopback; a direct remote client cannot spoof them.

Alternatively, direct non-loopback serving requires `--tls-cert` and `--tls-key`.

Restrict filesystem/ACL access to the private key and DB to the dedicated service account. Restrict inbound public traffic to the reverse proxy HTTPS port.

## 4. Build an enforcing Core-X client

On Windows, use the current packaging script. Supply the actual HTTPS base
URL when prompted, and the one-line base64 public key from the issuer:

```powershell
$IssuerUrl = Read-Host 'JMS issuer HTTPS base URL'
$PublicKey = (Get-Content -Raw -LiteralPath 'C:\CoreX-License\keys\license_signing_public.key').Trim()
.\scripts\Build-CoreX-Public.ps1 -LicensePublicKey $PublicKey -LicenseServerUrl $IssuerUrl
```

The script writes the customer Windows x64 ZIP to the release directory.

The production client embeds:

- the vendor **public** key;
- the HTTPS license-server URL;
- enforcement enabled.

The private signing key is never an ldflag and never belongs in the Core-X client tree.

## 5. Trial activation

The client attempts first activation automatically on startup. An administrator can also start the trial from the License page without an activation code. The server creates one durable six-calendar-month trial for that host.

Reinstall on the same physical host does not reset the trial. A new installation key is accepted automatically only when independent hardware fingerprint evidence corroborates the stored host record.

## 6. Create paid activation codes

Monthly:

```powershell
.\corex-license-server.exe code-create `
  --db C:\CoreX-License\data\license-server.db `
  --private-key C:\CoreX-License\keys\license_signing_private.key `
  --customer CUSTOMER-001 --plan monthly --terms 1 --actor abo-jasser
```

Annual:

```powershell
.\corex-license-server.exe code-create `
  --db C:\CoreX-License\data\license-server.db `
  --private-key C:\CoreX-License\keys\license_signing_private.key `
  --customer CUSTOMER-001 --plan annual --terms 1 --actor abo-jasser
```

Give the returned one-time code to the customer/operator to enter on the Core-X License page.

## 7. Renew an existing license

```powershell
.\corex-license-server.exe renew `
  --db C:\CoreX-License\data\license-server.db `
  --private-key C:\CoreX-License\keys\license_signing_private.key `
  --license JMS-CX-PAID-... --plan annual --terms 1 `
  --actor abo-jasser --reason '2027 annual renewal'
```

The client receives the new expiry on its next refresh.

## 8. Suspend / resume / revoke

```powershell
.\corex-license-server.exe suspend --db ... --private-key ... --license JMS-CX-... --actor abo-jasser --reason 'payment hold'
.\corex-license-server.exe resume  --db ... --private-key ... --license JMS-CX-... --actor abo-jasser --reason 'payment received'
.\corex-license-server.exe revoke  --db ... --private-key ... --license JMS-CX-... --actor abo-jasser --reason 'license terminated'
```

Revocation is intended as a terminal administrative action. Issue a new entitlement if a genuinely new commercial license is required.

## 9. Replace motherboard / move license

Create a one-time audited rebind code:

```powershell
.\corex-license-server.exe rebind-code `
  --db C:\CoreX-License\data\license-server.db `
  --private-key C:\CoreX-License\keys\license_signing_private.key `
  --license JMS-CX-PAID-... `
  --actor abo-jasser --reason 'motherboard replacement'
```

Enter that code on the replacement Core-X host. The existing license ID and expiry move to the replacement host; no new trial is created. If the entitlement is still a trial, the replacement host also inherits the original trial-consumed record so a later move cannot create a fresh trial.

## 10. Audit and inventory

```powershell
.\corex-license-server.exe license-list --db ... --private-key ...
.\corex-license-server.exe audit --db ... --private-key ... --limit 200
```

## 11. Backup policy

Back up the License Server database and signing key using a **separate secured server backup process**. Do not place the private signing key in normal Core-X customer backups.

Customer Core-X backup archives intentionally exclude `data/licensing/`; restore preserves the licensing state already belonging to the current Windows host.
