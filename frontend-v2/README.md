# Core-X web interface

The interface uses React, TypeScript and Vite. It talks to the Core-X Go API. Use Node.js 22.23.5 (see [.nvmrc](.nvmrc)).

From the frontend directory:

```text
npm ci
npm run build
```

The production frontend is written to `dist/` and served by Core-X. The [Windows build scripts](../scripts) place it next to the application with the expected directory structure.

For local UI development on Windows, first start a developer build of the API from the repository root against a disposable data directory:

```powershell
$env:COREX_DATA_DIR = Join-Path (Get-Location) 'data\dev'
$env:COREX_LISTEN_ADDR = '127.0.0.1:8585'
$env:COREX_DISABLE_ANNOUNCEMENT_DISCOVERY = '1'
go run ./cmd/discoverypro
```

In another terminal, run `npm run dev -- --host 127.0.0.1` from this directory, then open <http://127.0.0.1:5173>. Vite proxies `/api` requests to port 8585. Use a local browser for first-run administrator setup.
