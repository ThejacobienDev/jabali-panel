// Both shells show the same Yaseir credit.
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { JabaliFooter } from "./JabaliFooter";
import { ThemeModeProvider } from "../theme/ThemeModeContext";

describe("JabaliFooter", () => {
  it("links to Yaseir in a new tab", () => {
    render(
      <ThemeModeProvider>
        <JabaliFooter />
      </ThemeModeProvider>,
    );
    const link = screen.getByRole("link", { name: "Developed and operated by Yaseir" });
    expect(link.getAttribute("href")).toBe("https://yaseir.com/");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
  });
});
