import type { UiDevice } from "../models/UiDevice";
import { fromTrustedItemZ4 } from "./adapters/trustedAdapter.z4";

export async function fetchTrustedReadZ4(): Promise<UiDevice[]> {
  const res = await fetch("/api/trusted/list");
  const json = await res.json();
  const list = Array.isArray(json) ? json : [];
  return list.map(t => ({
    ...fromTrustedItemZ4(t),
    status: "unknown", // ثابت حسب قرارنا
  }));
}
