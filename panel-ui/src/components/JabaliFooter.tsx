import { Grid, Layout, theme } from "antd";
import { useThemeMode } from "../theme/ThemeModeContext";

export function JabaliFooter() {
  const { mode } = useThemeMode();
  const { token } = theme.useToken();
  const screens = Grid.useBreakpoint();
  const isWide = screens.lg !== false;
  return (
    <Layout.Footer style={{ display: "flex", justifyContent: isWide ? "flex-end" : "center", padding: isWide ? "8px 24px" : "8px 12px", background: mode === "dark" ? token.colorBgLayout : "#f9fafb" }}>
      <a href="https://yaseir.com/" target="_blank" rel="noopener noreferrer" style={{ color: "inherit", display: "inline-flex", alignItems: "center", gap: 6 }}>
        تطوير وتشغيل Yaseir
        <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false" width="16" height="16"><path d="M14 5h5v5M19 5l-8 8M18 13v5a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5" fill="none" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.8" /></svg>
      </a>
    </Layout.Footer>
  );
}
