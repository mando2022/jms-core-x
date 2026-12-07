import i18n from "i18next";
import { initReactI18next } from "react-i18next";

import ar from "./locales/ar.json";
import arEgy from "./locales/ar-egy.json";
import en from "./locales/en.json";

const STORAGE_KEY = "corex.lang";
const saved = localStorage.getItem(STORAGE_KEY);

// UI language selector: keep it simple (ar/en). If someone ever stores ar-egy, we still accept it.
const initial =
  saved === "en" || saved === "ar" || saved === "ar-egy" ? saved : "ar";

i18n.use(initReactI18next).init({
  resources: {
    ar: { translation: ar },
    "ar-egy": { translation: arEgy },
    en: { translation: en }
  },
  lng: initial,
  fallbackLng: { "ar-egy": ["ar","en"], ar: ["en"], default: ["en"] },
  interpolation: { escapeValue: false }
});

/**
 * Set UI language (persists + updates document direction).
 * NOTE: For Arabic UI ("ar"), we still support Egyptian messages via getMessageT().
 */
export const setLanguage = (lang: "ar" | "en" | "ar-egy") => {
  i18n.changeLanguage(lang);
  localStorage.setItem(STORAGE_KEY, lang);

  // Keep document in sync for RTL/LTR.
  const isArabic = lang === "ar" || lang === "ar-egy";
  document.documentElement.lang = isArabic ? "ar" : lang;
  document.documentElement.dir = isArabic ? "rtl" : "ltr";
};

// Backward-compatible API used by some UI components.
// Keep this named export to avoid breaking imports like: `import { setAppLanguage } from "../i18n"`.
export const setAppLanguage = setLanguage;

/**
 * Return the language used for system messages.
 * - If UI is Arabic (ar), messages use Egyptian Arabic (ar-egy) for a friendly tone.
 * - Otherwise, messages follow the current UI language.
 */
export const getMessageLang = (uiLang: string) =>
  uiLang === "ar" ? "ar-egy" : uiLang;

// Initialize document direction on first load.
try {
  const isArabic = initial === "ar" || initial === "ar-egy";
  document.documentElement.lang = isArabic ? "ar" : initial;
  document.documentElement.dir = isArabic ? "rtl" : "ltr";
} catch {
  // no-op
}

export default i18n;
