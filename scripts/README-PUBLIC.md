# Core-X 2.0.2 REV28 for Windows x64

1. Extract the whole ZIP to a folder you can write to, then run `START-CORE-X.cmd`.
2. Open `http://127.0.0.1:8585` and create your own administrator account.
3. Open **License** and choose **Start free six-month trial** with an internet
   connection. No activation code or payment is needed for the trial. The six
   calendar months start when the JMS issuer activates the device.
4. After the trial ends, enter a valid activation code. Your saved inventory,
   history, and settings stay on the computer. The signed offline verification
   lease lasts up to six days and never extends past the entitlement expiry.

Install Npcap separately if you use packet capture for discovery. The
distribution starts on loopback. For LAN access, configure
`COREX_LISTEN_ADDR`, `COREX_TLS_CERT_FILE`, and `COREX_TLS_KEY_FILE` for
the local HTTPS server before entering device credentials. Do not overwrite a
running installation. Back up existing systems and restart after upgrading.

Core-X sends the license issuer a derived device identity, proof of key
ownership and client version for verification. It does not send your managed
device inventory, Telegram token or backups to the issuer.
