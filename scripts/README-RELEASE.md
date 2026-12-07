# Core-X REV28 / JMS release handoff

Use the verified REV28 source and the pinned Go/Node versions. Keep the
customer client ZIP and the license server as separate artifacts. A continuity
backup with a configured administrator is not a customer deployment.

## Build and handoff

1. Back up the existing issuer database and signing key. Upgrade the issuer
   using the accompanying server executable and the same database and key.
   Keep its private signing key on the issuer host.
2. If the issuer has not yet been deployed, create its key pair once on the
   protected host, run it on loopback behind the JMS HTTPS reverse proxy, and
   verify its HTTPS health endpoint from a customer network. See
   [JMS License Server Deployment](../COREX_FIX7_LICENSE_SERVER_DEPLOYMENT.md). Keep consistent database backups
   alongside the signing key (including the entitlement and trial records).
3. On Windows with Go 1.27.4, Node.js 22.23.5, and PowerShell 7, build the product from
   this source. Supply the actual HTTPS base URL and existing Ed25519 public key:

       $PublicKey = (Get-Content -Raw C:\CoreX-License\keys\license_signing_public.key).Trim()
       .\scripts\Build-CoreX-Public.ps1 -LicensePublicKey $PublicKey -LicenseServerUrl $IssuerUrl

   Set $IssuerUrl from the live HTTPS configuration first. Only the public key
   goes into the client. A QA package is never a customer artifact.
4. Validate the generated ZIP hash and manifest. On a clean Windows host, run
   START-CORE-X.cmd; create a new admin, activate the trial, and test
   reboot and recovery of the Core-X process itself. Repeat with the upgrade
   path using a private backup and verify Npcap/ICMP, HTTP/HTTPS management,
   and an isolated Telegram bot. Do not send router reset/write commands into
   a customer network as part of release validation.

## Trial and renewal

The issuer grants one six-calendar-month trial per recorded host. The client
starts an automatic activation attempt when it first runs and also offers an
explicit button on License. Internet access to the JMS issuer is required for
first activation. The offline lease is up to six days, bounded by the end of
the trial or paid entitlement. After expiry monitoring and managed operations
pause; the account, read access to data, and License remain available. An
admin can restore operation with one JMS activation code. A definitive
suspension or revocation is persisted locally, so reconnecting offline does
not restore access. WMI hardware identity is preferred on Windows; MachineGuid
is the fallback when WMI is unavailable, so validate reinstallation behavior
on machines that must use the fallback.

## Existing data

Make an encrypted CXB1 backup before upgrading, retain the old installation as a
rollback copy, and put the data in its own protected location. Do not use sample
or continuity data as a default. A manual Telegram event with no historical
verified destination plan is not retargeted automatically; check failed
deliveries during the upgrade and send a new event if the intended recipient
has changed. History is preserved. Existing Telegram success receipts are not
replayed automatically.

For a loopback developer package before an issuer is ready, use
`Build-CoreX-QA.ps1` from the same directory. It does not deploy to GitHub.
