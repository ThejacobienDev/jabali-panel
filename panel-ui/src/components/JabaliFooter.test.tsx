import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { JabaliFooter } from "./JabaliFooter";
import { logoURL } from "../hooks/useBranding";

import { ThemeModeProvider } from "../theme/ThemeModeContext";

describe("JabaliFooter", () => {
  it("links to Yaseir in a new tab", () => {
    render(<ThemeModeProvider><JabaliFooter /></ThemeModeProvider>);
    const link = screen.getByRole("link", { name: /(?:Developed and operated by Yaseir|Yaseir)/ });
    expect(link.getAttribute("href")).toBe("https://yaseir.com/");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
  });
});

describe("logoURL", () => {
  it.each([
    ["light", false, "/images/yaseir-cloud.svg"],
    ["dark", false, "/images/yaseir-cloud.svg"],
    ["light", true, "/api/v1/branding/logo/light"],
    ["dark", true, "/api/v1/branding/logo/dark"],
  ] as const)("uses the %s logo (custom: %s)", (mode, hasCustom, expected) => {
    expect(logoURL(mode, hasCustom)).toBe(expected);
  });
});
