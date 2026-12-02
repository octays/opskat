import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { K8sPodFilesPanel } from "@/components/k8s/K8sPodFilesPanel";
import { K8sPodFileDownload } from "@clients/k8s";
import { EventsOn } from "@/lib/desktop";

/** 拿到某个传输进度事件的注册回调并注入一次载荷。 */
function emitTransferProgress(transferId: string, payload: unknown) {
  const call = vi.mocked(EventsOn).mock.calls.find((c) => c[0] === `transfer:progress:${transferId}`);
  if (!call) throw new Error(`no EventsOn listener for transfer:progress:${transferId}`);
  act(() => {
    call[1]!(payload as never);
  });
}

describe("K8sPodFilesPanel 传输状态展示", () => {
  beforeEach(() => {
    vi.mocked(K8sPodFileDownload).mockReset();
    vi.mocked(EventsOn).mockClear();
  });

  it("失败的传输把后端错误原因显示在条目下方", async () => {
    const user = userEvent.setup();
    vi.mocked(K8sPodFileDownload).mockResolvedValue("k8s-1");

    render(<K8sPodFilesPanel assetId={1} namespace="default" podName="api" containers={[{ name: "app" }]} />);

    await user.click(screen.getByText("asset.k8sPodFiles"));
    await user.type(screen.getByPlaceholderText("/var/log/app.log"), "/etc/hosts");
    await user.click(screen.getByRole("button", { name: "asset.k8sFileDownloadAction" }));

    emitTransferProgress("k8s-1", {
      status: "error",
      error: "下载失败: command terminated with exit code 2 (tar: /etc/hosts: Cannot open: No such file)",
    });

    expect(await screen.findByText(/Cannot open: No such file/)).toBeInTheDocument();
  });
});
