import { useEffect, useState } from "react";
import { Navigate } from "react-router-dom";

type MeResponse = {
  ok: boolean;
  authenticated?: boolean;
};

export function RequireAuth({ children }: { children: any }) {
  const [state, setState] = useState<"loading" | "authed" | "nope">("loading");

  useEffect(() => {
    fetch("/api/auth/me")
      .then((r) => r.json())
      .then((m: MeResponse) => setState(m?.authenticated ? "authed" : "nope"))
      .catch(() => setState("nope"));
  }, []);

  if (state === "loading") return null;
  if (state === "nope") return <Navigate to="/login" replace />;
  return children;
}
