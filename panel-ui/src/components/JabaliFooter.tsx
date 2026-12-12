import { ExportOutlined } from "@icons";
import { Grid, Layout, theme } from "antd";
import { useTranslation } from "react-i18next";

export function JabaliFooter() {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const screens = Grid.useBreakpoint();

  return (
    <Layout.Footer
      style={{
        display: "flex",
        justifyContent: screens.lg ? "flex-end" : "center",
        background: token.colorBgLayout,
        padding: "8px 24px",
      }}
    >
      <a
        href="https://yaseir.com/"
        target="_blank"
        rel="noreferrer"
        style={{ color: "inherit", display: "inline-flex", alignItems: "center", gap: 6 }}
      >
        {t("jabalifooter.yaseir_credit", "Developed and operated by Yaseir")}
        <ExportOutlined aria-hidden />
      </a>
    </Layout.Footer>
  );
}
