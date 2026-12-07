import { useEffect, useMemo, useState } from "react";

type UserRow = {
  username: string;
  role: string;
  disabled: boolean;
  created_utc?: string;
};

type Role = "admin" | "operator" | "viewer";

async function apiListUsers(): Promise<UserRow[]> {
  const res = await fetch("/api/users/list");
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

async function apiCreateUser(username: string, password: string, role: Role): Promise<any> {
  const res = await fetch("/api/users/create", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, password, role }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

async function apiSetRole(username: string, role: Role): Promise<any> {
  const res = await fetch("/api/users/set_role", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, role }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

async function apiSetDisabled(username: string, disabled: boolean): Promise<any> {
  const res = await fetch("/api/users/set_disabled", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username, disabled }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export function UsersManagementPage() {
  const [rows, setRows] = useState<UserRow[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const [newUsername, setNewUsername] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [newRole, setNewRole] = useState<Role>("operator");

  async function reload() {
    setErr(null);
    setBusy(true);
    try {
      const data = await apiListUsers();
      setRows(data);
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    reload();
  }, []);

  const sorted = useMemo(() => {
    return [...rows].sort((a, b) => a.username.localeCompare(b.username));
  }, [rows]);

  async function createUser() {
    setErr(null);
    setBusy(true);
    try {
      await apiCreateUser(newUsername, newPassword, newRole);
      setNewUsername("");
      setNewPassword("");
      setNewRole("operator");
      await reload();
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  async function toggle(u: UserRow) {
    setErr(null);
    setBusy(true);
    try {
      await apiSetDisabled(u.username, !u.disabled);
      await reload();
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div style={{ padding: 18 }}>
      <div style={{ fontSize: 18, fontWeight: 800, marginBottom: 8 }}>Users</div>
      <div style={{ opacity: 0.8, marginBottom: 14 }}>
        Create or disable users. (Admin only)
      </div>

      {err && (
        <div style={{ marginBottom: 12, padding: 10, borderRadius: 12, background: "rgba(255,0,0,0.08)", border: "1px solid rgba(255,0,0,0.25)" }}>
          {err}
        </div>
      )}

      <div style={{ padding: 14, borderRadius: 16, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(0,0,0,0.18)", marginBottom: 14 }}>
        <div style={{ fontWeight: 700, marginBottom: 10 }}>Add user</div>
        <div style={{ display: "flex", gap: 10, flexWrap: "wrap" }}>
          <input
            value={newUsername}
            onChange={(e) => setNewUsername(e.target.value)}
            placeholder="Username"
            style={{ flex: "1 1 220px", padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
          />
          <input
            type="password"
            value={newPassword}
            onChange={(e) => setNewPassword(e.target.value)}
            placeholder="Password (min 8)"
            style={{ flex: "1 1 220px", padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
          />
          <select
            value={newRole}
            onChange={(e) => setNewRole(e.target.value as Role)}
            style={{ flex: "0 1 180px", padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
          >
            <option value="operator">Operator</option>
            <option value="viewer">Viewer</option>
          </select>

          <button
            disabled={busy || !newUsername || !newPassword}
            onClick={createUser}
            style={{ padding: "10px 12px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(255,255,255,0.10)", color: "inherit", cursor: "pointer" }}
          >
            Add
          </button>
        </div>
        <div style={{ fontSize: 12, opacity: 0.75, marginTop: 10 }}>
          Tip: Use strong passwords. You can disable a user anytime.
        </div>
      </div>

      <div style={{ padding: 14, borderRadius: 16, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(0,0,0,0.18)" }}>
        <div style={{ fontWeight: 700, marginBottom: 10 }}>Existing users</div>
        <div style={{ overflowX: "auto" }}>
          <table style={{ width: "100%", borderCollapse: "collapse" }}>
            <thead>
              <tr style={{ textAlign: "left", opacity: 0.8 }}>
                <th style={{ padding: "10px 8px" }}>Username</th>
                <th style={{ padding: "10px 8px" }}>Role</th>
                <th style={{ padding: "10px 8px" }}>Status</th>
                <th style={{ padding: "10px 8px" }}>Action</th>
              </tr>
            </thead>
            <tbody>
              {sorted.map((u) => (
                <tr key={u.username} style={{ borderTop: "1px solid rgba(255,255,255,0.08)" }}>
                  <td style={{ padding: "10px 8px", fontWeight: 700 }}>{u.username}</td>
                  <td style={{ padding: "10px 8px" }}>
                    {u.role === "admin" ? (
                      "admin"
                    ) : (
                      <select
                        value={u.role as Role}
                        disabled={busy}
                        onChange={async (e) => {
                          try {
                            setBusy(true);
                            await apiSetRole(u.username, e.target.value as Role);
                            await reload();
                          } catch (e: any) {
                            setErr(String(e?.message || e));
                          } finally {
                            setBusy(false);
                          }
                        }}
                        style={{ padding: "6px 8px", borderRadius: 10, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(0,0,0,0.25)", color: "inherit" }}
                      >
                        <option value="operator">operator</option>
                        <option value="viewer">viewer</option>
                      </select>
                    )}
                  </td>
                  <td style={{ padding: "10px 8px" }}>{u.disabled ? "Disabled" : "Active"}</td>
                  <td style={{ padding: "10px 8px" }}>
                    <button
                      disabled={busy || u.role === "admin"}
                      onClick={() => toggle(u)}
                      style={{ padding: "6px 10px", borderRadius: 12, border: "1px solid rgba(255,255,255,0.14)", background: "rgba(255,255,255,0.08)", color: "inherit", cursor: "pointer" }}
                      title={u.role === "admin" ? "Admin cannot be disabled here" : ""}
                    >
                      {u.disabled ? "Enable" : "Disable"}
                    </button>
                  </td>
                </tr>
              ))}
              {sorted.length === 0 && (
                <tr>
                  <td colSpan={4} style={{ padding: "10px 8px", opacity: 0.7 }}>
                    No users found.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>

        <div style={{ fontSize: 12, opacity: 0.75, marginTop: 10 }}>
          Note: For safety, the admin account cannot be disabled from this page.
        </div>
      </div>
    </div>
  );
}
