import { Grid, Layout, Space, theme, Typography } from "antd";
import { useThemeMode } from "../theme/ThemeModeContext";
import { logoURL, useBranding } from "../hooks/useBranding";

export function JabaliFooter() {
  const { mode } = useThemeMode();
  const { hasLogoLight, hasLogoDark } = useBranding();
  const { token } = theme.useToken();
  const screens = Grid.useBreakpoint();
  const isWide = screens.lg !== false;
  const variant = mode === "dark" ? "dark" : "light";
  const logo = logoURL(variant, variant === "dark" ? hasLogoDark : hasLogoLight);
  return (
    <Layout.Footer style={{ display: "flex", flexDirection: isWide ? "row" : "column", alignItems: "center", justifyContent: isWide ? "space-between" : "center", gap: isWide ? 16 : 8, padding: isWide ? "8px 24px" : "8px 12px", background: mode === "dark" ? token.colorBgLayout : "#f9fafb" }}>
      <Space size={12}>
        <img src={logo} alt="Yaseir" style={{ height: 32, width: "auto" }} />
        <div>
          <Typography.Text strong style={{ display: "block" }}><a href="https://yaseir.com/" target="_blank" rel="noopener noreferrer" style={{ color: "inherit" }}>Yaseir Panel</a></Typography.Text>
          {screens.sm !== false && <Typography.Text type="secondary">Web Hosting Control Panel</Typography.Text>}
          <a href="https://github.com/ThejacobienDev/jabali-panel/tree/codex/yaseir-branding-74" target="_blank" rel="noopener noreferrer" style={{ display: "block", fontSize: 12 }}>المصدر والرخصة</a>
        </div>
      </Space>
      <a href="https://yaseir.com/" target="_blank" rel="noopener noreferrer" style={{ color: "inherit", display: "inline-flex", alignItems: "center", gap: 6 }}>
        تطوير وتشغيل Yaseir
        <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false" width="16" height="16"><path d="M14 5h5v5M19 5l-8 8M18 13v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5" fill="none" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.8" /></svg>
      </a>
    </Layout.Footer>
  );
}
