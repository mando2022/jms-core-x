import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import LoginHeroBrand from "../components/Brand/LoginHeroBrand";
import { Button } from "../components/ui";

type MeResponse = {
  ok: boolean;
  bootstrapped?: boolean;
  authenticated?: boolean;
  username?: string;
  role?: string;
};

async function apiMe(): Promise<MeResponse> {
  const res = await fetch("/api/auth/me");
  return await res.json();
}

async function apiLogin(username: string, password: string): Promise<any> {
  const res = await fetch("/api/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

async function apiBootstrap(username: string, password: string): Promise<any> {
  const res = await fetch("/api/auth/bootstrap", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export function LoginPage() {
  const nav = useNavigate();
  const [mode, setMode] = useState<"login" | "bootstrap">("login");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    apiMe().then((m) => {
      if (m?.authenticated) nav("/dashboard", { replace: true });
      if (m?.bootstrapped === false) setMode("bootstrap");
    }).catch(() => {});
  }, [nav]);

  async function submit() {
    setErr(null);
    setBusy(true);
    try {
      if (mode === "bootstrap") {
        await apiBootstrap(username, password);
      } else {
        await apiLogin(username, password);
      }
      nav("/dashboard", { replace: true });
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="corexAuthBg" style={{ minHeight: "100vh", display: "grid", placeItems: "center", padding: 20 }}>
      <div className="corexLoginCard" style={{ width: "100%", maxWidth: 520, padding: 18, borderRadius: 16, background: "rgba(0,0,0,0.25)", border: "1px solid rgba(255,255,255,0.12)" }}>
        <LoginHeroBrand
          org="JMS"
          title="Core-X"
          tagline={"NETWORK OPERATIONS\nCONSOLE"}
          subtitle={mode === "bootstrap" ? "CREATE ADMIN" : "SIGN IN"}
        />

        {err && (
          <div style={{ marginBottom: 12, padding: 10, borderRadius: 12, background: "rgba(255,0,0,0.08)", border: "1px solid rgba(255,0,0,0.25)" }}>
            {err}
          </div>
        )}

        <div style={{ display: "grid", gap: 10 }}>
          <input
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder="Username"
            style={{ padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
          />
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="Password (min 8)"
            style={{ padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
          />
          <Button
            variant="primary"
            loading={busy}
            disabled={busy || !username || !password}
            onClick={submit}
            style={{ padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(255,255,255,0.10)", color: "inherit", cursor: "pointer" }}
          >
            {mode === "bootstrap" ? "Create Admin" : "Login"}
          </Button>

          {mode === "login" && (
            <div style={{ fontSize: 12, opacity: 0.75 }}>
              If this is a fresh install with no users, open this page on the same machine (localhost) to create the admin account.
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
