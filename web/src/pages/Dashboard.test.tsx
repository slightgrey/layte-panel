import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SupportNote } from "./Dashboard";

describe("SupportNote", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("says until when the distribution ships security updates", () => {
    vi.setSystemTime(new Date("2029-05-31T12:00:00Z")); // the last day still counts
    render(<SupportNote by="Ubuntu" until="2029-05-31" />);
    expect(screen.getByText("Security updates from Ubuntu until May 2029")).toBeInTheDocument();
  });

  it("says so once support has ended", () => {
    vi.setSystemTime(new Date("2029-06-01T00:00:00Z"));
    render(<SupportNote by="Ubuntu" until="2029-05-31" />);
    expect(screen.getByText("Ubuntu's standard security updates ended in May 2029")).toBeInTheDocument();
  });
});
