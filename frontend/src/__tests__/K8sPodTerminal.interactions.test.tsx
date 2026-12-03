import { describe, it, expect, beforeEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { K8sPodTerminal } from "@/components/k8s/K8sPodTerminal";
import { StartK8sPodTerminal, StopK8sPodTerminal, WriteK8sPodTerminal, ResizeK8sPodTerminal } from "@clients/k8s";
import { ClipboardSetText } from "@/lib/desktop";
import { useTerminalThemeStore } from "@/stores/terminalThemeStore";
import { getOrCreateTerminal, disposeTerminal } from "@/components/terminal/terminalRegistry";

const fake = vi.hoisted(() => {
  const listeners = { data: [] as Array<(d: string) => void>, selection: [] as Array<() => void> };
  const term = {
    options: { theme: undefined as object | undefined, fontSize: 14, fontFamily: "", scrollback: 1000 },
    cols: 80,
    rows: 24,
    getSelection: vi.fn(() => "hello-selected"),
    selectAll: vi.fn(),
    focus: vi.fn(),
    reset: vi.fn(),
    write: vi.fn(),
    onData: vi.fn((cb: (d: string) => void) => {
      listeners.data.push(cb);
      return { dispose: vi.fn() };
    }),
    onSelectionChange: vi.fn((cb: () => void) => {
      listeners.selection.push(cb);
      return { dispose: vi.fn() };
    }),
  };
  const inst = {
    term,
    fitAddon: { fit: vi.fn(), proposeDimensions: vi.fn(() => ({ cols: 80, rows: 24, colsAndViewport: 80 })) },
    container: document.createElement("div"),
    bridge: {
      setShortcuts: vi.fn(),
      setOnCopy: vi.fn(),
      setOnPaste: vi.fn(),
      setOnSelectAll: vi.fn(),
      setOnFind: vi.fn(),
    },
    urlHighlighter: { setActive: vi.fn(), setEnabled: vi.fn(), setColor: vi.fn() },
    clipboardOsc52: { setEnabled: vi.fn() },
    searchAddon: {},
  };
  return { term, inst, listeners };
});

vi.mock("@/components/terminal/terminalRegistry", () => ({
  getOrCreateTerminal: vi.fn(() => fake.inst),
  getTerminalInstance: vi.fn(() => fake.inst),
  disposeTerminal: vi.fn(),
  pasteFromClipboard: vi.fn(),
  shouldActivateTerminalUrl: () => true,
}));

describe("K8sPodTerminal 交互与设置联动", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(StartK8sPodTerminal).mockResolvedValue("be-1" as never);
    vi.mocked(WriteK8sPodTerminal).mockResolvedValue(undefined as never);
    vi.mocked(ResizeK8sPodTerminal).mockResolvedValue(undefined as never);
    vi.mocked(StopK8sPodTerminal).mockReset();
    useTerminalThemeStore.setState({ fontSize: 14, copyBehavior: "select-copy-right-paste" });
  });

  it("设置里改字号/主题是热更新：终端实例不重建，只改 options", async () => {
    render(
      <K8sPodTerminal
        assetId={1}
        namespace="default"
        podName="api"
        containers={[{ name: "app" }]}
        container="app"
        onContainerChange={() => {}}
        active
      />
    );
    await waitFor(() => expect(StartK8sPodTerminal).toHaveBeenCalled());
    expect(getOrCreateTerminal).toHaveBeenCalledTimes(1);

    act(() => {
      useTerminalThemeStore.setState({ fontSize: 20 });
    });

    expect(fake.term.options.fontSize).toBe(20);
    expect(getOrCreateTerminal).toHaveBeenCalledTimes(1);
    expect(disposeTerminal).not.toHaveBeenCalled();
    expect(fake.inst.fitAddon.fit).toHaveBeenCalled();
  });

  it("select-copy 模式：松开鼠标时选区自动进剪贴板", async () => {
    render(
      <K8sPodTerminal
        assetId={1}
        namespace="default"
        podName="api"
        containers={[{ name: "app" }]}
        container="app"
        onContainerChange={() => {}}
        active
      />
    );
    await waitFor(() => expect(StartK8sPodTerminal).toHaveBeenCalled());

    fireEvent.mouseUp(screen.getByTestId("k8s-pod-terminal-wrapper"));

    await waitFor(() => expect(ClipboardSetText).toHaveBeenCalledWith("hello-selected"));
  });

  it("terminalRegistry 会话句柄在容器切换/卸载时销毁", async () => {
    const view = render(
      <K8sPodTerminal
        assetId={1}
        namespace="default"
        podName="api"
        containers={[{ name: "app" }, { name: "sidecar" }]}
        container="app"
        onContainerChange={() => {}}
        active
      />
    );
    await waitFor(() => expect(StartK8sPodTerminal).toHaveBeenCalledWith(1, "default", "api", "app", 80, 24));
    expect(StopK8sPodTerminal).not.toHaveBeenCalled();

    // 切容器 = 换会话句柄：旧终端销毁、新会话启动
    view.rerender(
      <K8sPodTerminal
        assetId={1}
        namespace="default"
        podName="api"
        containers={[{ name: "app" }, { name: "sidecar" }]}
        container="sidecar"
        onContainerChange={() => {}}
        active
      />
    );
    await waitFor(() => expect(StartK8sPodTerminal).toHaveBeenCalledWith(1, "default", "api", "sidecar", 80, 24));
    expect(StopK8sPodTerminal).toHaveBeenCalledWith("be-1");
    expect(disposeTerminal).toHaveBeenCalled();

    vi.mocked(StartK8sPodTerminal).mockResolvedValue("be-2" as never);
    view.unmount();
    expect(disposeTerminal).toHaveBeenCalled();
  });
});
