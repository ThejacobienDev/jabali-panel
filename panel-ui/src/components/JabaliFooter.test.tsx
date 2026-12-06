// The footer invites people to translate Jabali on Weblate, in both shells.
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";

import { JabaliFooter } from "./JabaliFooter";
import { ThemeModeProvider } from "../theme/ThemeModeContext";

function renderFooter(mode: "light" | "dark", hasCustom: boolean) {
  window.localStorage.setItem("jabali.themeMode", mode);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(["branding", "public"], {
    has_logo_light: hasCustom,
    has_logo_dark: hasCustom,
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <ThemeModeProvider><JabaliFooter /></ThemeModeProvider>
    </QueryClientProvider>,
  );
}

describe("JabaliFooter", () => {
  afterEach(() => window.localStorage.removeItem("jabali.themeMode"));
  it("links to the Weblate project in a new tab", () => {
    renderFooter("light", false);
    const link = screen.getByRole("link", { name: "Translate Jabali into your language" });
    expect(link.getAttribute("href")).toBe("https://translate.jabali-panel.com/engage/jabali-panel/");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
  });

  it.each([
    ["light", false, "/images/jabali_logo.svg"],
    ["dark", false, "/images/jabali_logo_dark.svg"],
    ["light", true, "/api/v1/branding/logo/light"],
    ["dark", true, "/api/v1/branding/logo/dark"],
  ] as const)("uses the %s logo (custom: %s)", (mode, hasCustom, expected) => {
    renderFooter(mode, hasCustom);
    expect(screen.getByRole("img", { name: "Jabali" }).getAttribute("src")).toBe(expected);
  });
});
