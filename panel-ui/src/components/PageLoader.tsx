import { useTranslation } from "react-i18next";
import cloudLoader from "../assets/yaseir-cloud-loader.svg";
import "./PageLoader.css";

export function PageLoader() {
  const { t } = useTranslation();
  return (
    <div className="yaseir-page-loader" role="status" aria-label={t("pageLoading")}>
      <img src={cloudLoader} alt="" />
    </div>
  );
}
