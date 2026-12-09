import { useTranslation } from "react-i18next";
import arabicLogo from "../assets/yaseir-cloud-logo-ar-v2.svg";
import englishLogo from "../assets/yaseir-cloud-logo-en.svg";

export function isYaseirBrand(name: string) {
  return /^(?:Yaseir(?: Panel| Cloud)?|يسير(?: كلاود)?)?$/i.test(name.trim());
}

export function YaseirCloudLogo({ height }: { height: number }) {
  const { t, i18n } = useTranslation();
  const arabic = i18n.resolvedLanguage === "ar";

  return (
    <img
      src={arabic ? arabicLogo : englishLogo}
      alt={t("login.cloudBrand")}
      style={{ display: "block", height, width: "auto", maxWidth: "100%", objectFit: "contain" }}
    />
  );
}
