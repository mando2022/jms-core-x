import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Badge } from "../components/ui";
import { product } from "../product/identity";
import "./product.css";

export function AboutPage() {
  const { t } = useTranslation();
  const capabilities = ["discovery", "management", "monitoring", "topology", "geography", "automation", "incidents", "notifications", "access", "backup"];
  return <main className="cxProductPage">
    <header className="cxProductHero">
      <Badge tone="info">{t("product.platform")}</Badge>
      <h1>{product.name}</h1>
      <p className="cxProductLead">{t("product.tagline")}</p>
      <p>{t("product.summary")}</p>
    </header>
    <section className="cxProductCard" aria-labelledby="capabilities-title">
      <h2 id="capabilities-title">{t("product.capabilities")}</h2>
      <ul className="cxProductCapabilities">{capabilities.map(key => <li key={key}>{t(`product.${key}`)}</li>)}</ul>
    </section>
    <div className="cxProductColumns">
      <section className="cxProductCard"><h2>{product.company}</h2><p>{t("product.companyDescription")}</p><p>{t("product.developedBy")}</p></section>
      <section className="cxProductCard"><h2>{product.engineer}</h2><p>{t("product.developerRole")}</p><p>{t("product.engineeredBy")}</p></section>
    </div>
    <footer className="cxProductCard cxProductMeta">
      <span>{product.name} · {t("product.version")} {product.version}</span>
      <Link className="cxUiButton cxUiButton--secondary cxUiButton--md" to="/license">{t("product.license")}</Link>
      <span>© {new Date().getFullYear()} {product.company}</span>
    </footer>
  </main>;
}
export default AboutPage;
