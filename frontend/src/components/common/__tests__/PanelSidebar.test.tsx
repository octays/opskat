import { describe, it, expect, beforeEach } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { PanelSidebar } from "../PanelSidebar";

function drag(handle: HTMLElement, from: number, to: number) {
  fireEvent.mouseDown(handle, { clientX: from });
  fireEvent.mouseMove(document, { clientX: to });
  fireEvent.mouseUp(document);
}

describe("PanelSidebar", () => {
  beforeEach(() => localStorage.clear());

  it("persists the dragged width per panel type and restores it on remount", () => {
    const { unmount } = render(
      <PanelSidebar panelType="redis" title="Keys">
        body
      </PanelSidebar>
    );
    drag(screen.getByTestId("redis-sidebar-resize"), 100, 160);
    const saved = Number(localStorage.getItem("redis_sidebar_width"));
    expect(saved).toBeGreaterThan(220);
    unmount();

    render(
      <PanelSidebar panelType="redis" title="Keys">
        body
      </PanelSidebar>
    );
    expect(screen.getByTestId("redis-sidebar")).toHaveStyle({ width: `${saved}px` });
    expect(localStorage.getItem("mongodb_sidebar_width")).toBeNull();
  });

  it("clamps drags to the shared range", () => {
    render(
      <PanelSidebar panelType="k8s" title="Cluster">
        body
      </PanelSidebar>
    );
    drag(screen.getByTestId("k8s-sidebar-resize"), 0, 5000);
    expect(localStorage.getItem("k8s_sidebar_width")).toBe("420");
    drag(screen.getByTestId("k8s-sidebar-resize"), 5000, -5000);
    expect(localStorage.getItem("k8s_sidebar_width")).toBe("160");
  });

  it("covers the page while dragging so the drag is not lost to the content underneath", () => {
    render(
      <PanelSidebar panelType="k8s" title="Cluster">
        body
      </PanelSidebar>
    );
    const handle = screen.getByTestId("k8s-sidebar-resize");
    fireEvent.mouseDown(handle, { clientX: 100 });
    expect(screen.getByTestId("k8s-sidebar-resize-overlay")).toBeInTheDocument();
    fireEvent.mouseUp(document);
    expect(screen.queryByTestId("k8s-sidebar-resize-overlay")).toBeNull();
  });

  it("renders without a filter row when none is given", () => {
    render(
      <PanelSidebar panelType="kafka" title="Topics" actions={<button>act</button>}>
        body
      </PanelSidebar>
    );
    expect(screen.getByText("Topics")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "act" })).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("hides the sidebar via the header button and restores it with the saved width", () => {
    render(
      <PanelSidebar panelType="k8s" title="Cluster">
        body
      </PanelSidebar>
    );
    const before = screen.getByTestId("k8s-sidebar");
    const width = before.style.width;
    expect(screen.getByText("body")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "panel.hideSidebar" }));

    expect(screen.queryByTestId("k8s-sidebar")).not.toBeInTheDocument();
    expect(screen.queryByTestId("k8s-sidebar-resize")).not.toBeInTheDocument();
    expect(screen.queryByText("body")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "panel.showSidebar" }));

    expect(screen.getByTestId("k8s-sidebar")).toHaveStyle({ width });
    expect(screen.getByText("body")).toBeInTheDocument();
  });

  it("keeps the sidebar hidden across remounts, per panel type", () => {
    const { unmount } = render(
      <PanelSidebar panelType="k8s" title="Cluster">
        body
      </PanelSidebar>
    );
    fireEvent.click(screen.getByRole("button", { name: "panel.hideSidebar" }));
    unmount();

    render(
      <PanelSidebar panelType="k8s" title="Cluster">
        body
      </PanelSidebar>
    );
    expect(screen.queryByTestId("k8s-sidebar")).not.toBeInTheDocument();

    render(
      <PanelSidebar panelType="redis" title="Keys">
        body
      </PanelSidebar>
    );
    expect(screen.getByTestId("redis-sidebar")).toBeInTheDocument();
  });
});
