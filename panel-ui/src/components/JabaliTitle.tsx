// JabaliTitle — brand lockup (SVG logo + wordmark) at the top of the Sider.
//
// The SVG swaps between light/dark variants to stay legible against the
// current sider background. Operator branding (M28) overrides both the
// logo source and the wordmark text via useBranding; empty brand text
// falls back to "Jabali".
import { Typography } from "antd";
import { useThemeMode } from "../theme/ThemeModeContext";
import { logoURL, useBranding } from "../hooks/useBranding";
import { YaseirCloudLogo, isYaseirBrand } from "./YaseirCloudLogo";

interface JabaliTitleProps {
  collapsed?: boolean;
  text?: string;
  /** Fit the Yaseir logo next to the navigation button on smaller screens. */
  compact?: boolean;
}

export function JabaliTitle({
  collapsed = false,
  text,
  compact = false,
}: JabaliTitleProps) {
  const { mode } = useThemeMode();
  const { brandText, hasLogoLight, hasLogoDark } = useBranding();
  const variant: "light" | "dark" = mode === "dark" ? "dark" : "light";
  const src = logoURL(variant, variant === "dark" ? hasLogoDark : hasLogoLight);
  const label = text ?? brandText ?? "Yaseir";

  if (!collapsed && isYaseirBrand(label)) {
    return (
      <div
        style={{
          flexShrink: compact ? 1 : 0,
          minWidth: 0,
          ...(mode === "dark" && { borderRadius: 6, background: "#fff", padding: "4px 6px" }),
        }}
      >
        <YaseirCloudLogo height={compact ? 24 : 36} />
      </div>
    );
  }

  if (compact) return null;

  return (
    <div style={{ display: "flex", alignItems: "center", gap: 12, flexShrink: 0 }}>
      <img
        src={src}
        alt={label || "Yaseir"}
        style={{ height: 32, width: "auto", flexShrink: 0 }}
      />
      {!collapsed && (
        <Typography.Title level={2} style={{ margin: 0 }}>
          {label || "Yaseir"}
        </Typography.Title>
      )}
    </div>
  );
}
