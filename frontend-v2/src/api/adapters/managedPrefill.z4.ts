import type { Group } from "../groups.z4";
import type { UiDevice } from "../../models/UiDevice";
import { normalizeIp, normalizeMac } from "./normalize";

export type ManagedPrefill = {
  mac: string;
  ipv4: string;
  name?: string;
  dtype?: string;
  comment?: string;
  group?: string;
  groups?: Group[];
};

function clean(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

function normalizedEvidence(v: unknown): string {
  return clean(v)
    .toLowerCase()
    .replace(/[_./\\-]+/g, " ")
    .replace(/[^a-z0-9]+/g, " ")
    .trim();
}

function evidenceContains(haystack: string, needle: string): boolean {
  if (!haystack || !needle) return false;
  return (` ${haystack} `).includes(` ${needle} `);
}

/**
 * Select a firmware group only when the discovered evidence points to exactly
 * one existing firmware group. This intentionally refuses ambiguous matches:
 * onboarding must never guess a firmware/OS membership.
 */
export function inferDetectedFirmwareGroup(device: UiDevice, groups: Group[]): Group | undefined {
  const firmwareGroups = (Array.isArray(groups) ? groups : []).filter(
    (g) => String((g as any)?.group_type || "").toLowerCase() === "firmware",
  );
  if (firmwareGroups.length === 0) return undefined;

  const evidence = [
    device.firmware,
    device.version,
    device.platform,
    device.type,
    device.vendor,
    device.model,
    device.desc,
    ...(device.sources || []),
  ]
    .map(normalizedEvidence)
    .filter(Boolean)
    .join(" ");

  if (!evidence) return undefined;

  const matches = firmwareGroups.filter((g) => {
    const candidates = [g.name, (g as any)?.description]
      .map(normalizedEvidence)
      .filter((x) => x.length >= 3);
    return candidates.some((candidate) => evidenceContains(evidence, candidate));
  });

  return matches.length === 1 ? matches[0] : undefined;
}

/**
 * Preserve the historic Core-X Add-to-Managed workflow while feeding it the
 * richer JMS-derived announcement data. Role/location are deliberately left
 * for the operator because Core-X requires them and discovery cannot infer
 * them safely.
 */
export function buildManagedPrefillFromDetected(device: UiDevice, groups: Group[]): ManagedPrefill | null {
  const mac = normalizeMac(device.mac);
  if (!mac) return null;

  const firmwareGroup = inferDetectedFirmwareGroup(device, groups);
  const name = clean(device.hostname) || clean(device.displayName) || clean(device.model);

  // Preserve the historic Core-X behavior first: the detected Type is what the
  // Add flow used to copy into dtype. Newer discovery fields are only direct
  // evidence fallbacks when Type is absent.
  const dtype = clean(device.type) || clean(device.platform) || clean(device.vendor);

  return {
    mac,
    ipv4: normalizeIp(device.ip) || clean(device.ip),
    name,
    dtype,
    comment: "",
    group: "",
    groups: firmwareGroup ? [firmwareGroup] : [],
  };
}
