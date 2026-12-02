import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { K8sClusterPage } from "@/components/k8s/K8sClusterPage";
import { GetK8sClusterInfo, GetK8sNamespaceResources } from "@clients/k8s";
import type * as asset_entity from "@bindings/github.com/octays/opskat/internal/model/entity/asset_entity/models";

const clusterInfo = {
  version: "1.34.1",
  platform: "linux/amd64",
  nodes: [],
  namespaces: [{ name: "default", status: "Active" }],
};

const namespaceResources = {
  namespace: "default",
  pods: 3,
  deployments: 0,
  services: 0,
  config_maps: 0,
  secrets: 0,
  pvcs: 0,
  service_accounts: 0,
};

describe("K8sClusterPage sidebar namespace load state", () => {
  beforeEach(() => {
    vi.mocked(GetK8sClusterInfo).mockReset();
    vi.mocked(GetK8sNamespaceResources).mockReset();
  });

  it("renders the sidebar cluster version once — GitVersion already carries the v prefix", async () => {
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(
      JSON.stringify({ ...clusterInfo, version: "v1.31.5+k3s1" }) as never
    );
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);

    render(
      <K8sClusterPage
        asset={{ ID: 99102, Name: "k8s", Type: "k8s", Config: '{"namespace":"default"}' } as asset_entity.Asset}
      />
    );

    const sidebar = await screen.findByTestId("k8s-sidebar");
    expect(await within(sidebar).findByText("v1.31.5+k3s1")).toBeInTheDocument();
    expect(within(sidebar).queryByText("vv1.31.5+k3s1")).not.toBeInTheDocument();
  });

  it("collapses the namespaces section in the sidebar", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);

    render(
      <K8sClusterPage
        asset={{ ID: 99103, Name: "k8s", Type: "k8s", Config: '{"namespace":"default"}' } as asset_entity.Asset}
      />
    );

    const sidebar = await screen.findByTestId("k8s-sidebar");
    expect(within(sidebar).getByText("default")).toBeInTheDocument();

    // 点「命名空间」分组头：整个命名空间列表折叠
    await user.click(within(sidebar).getByText("asset.k8sNamespaces"));
    expect(within(sidebar).queryByText("default")).not.toBeInTheDocument();

    // 概览与节点分组不受影响
    expect(within(sidebar).getByText("asset.k8sClusterOverview")).toBeInTheDocument();
    expect(within(sidebar).getByText("asset.k8sNodes")).toBeInTheDocument();

    // 再点一次展开
    await user.click(within(sidebar).getByText("asset.k8sNamespaces"));
    expect(within(sidebar).getByText("default")).toBeInTheDocument();
  });

  it("shows the namespace failure reason with a retry in the sidebar, and retry reloads it", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockRejectedValueOnce(new Error("namespaces is forbidden"));

    render(
      <K8sClusterPage
        asset={{ ID: 99101, Name: "k8s", Type: "k8s", Config: '{"namespace":"default"}' } as asset_entity.Asset}
      />
    );

    const sidebar = await screen.findByTestId("k8s-sidebar");
    const alert = await within(sidebar).findByRole("alert");
    expect(alert).toHaveTextContent("namespaces is forbidden");

    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    await user.click(within(alert).getByTestId("async-state-retry"));
    expect(await within(sidebar).findByText("asset.k8sPods")).toBeInTheDocument();
    expect(within(sidebar).queryByRole("alert")).not.toBeInTheDocument();
  });
});
