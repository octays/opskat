import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { K8sClusterPage } from "@/components/k8s/K8sClusterPage";
import { GetK8sClusterInfo, GetK8sNamespacePods, GetK8sNamespaceResources, GetK8sPodDetail } from "@clients/k8s";
import type * as asset_entity from "@bindings/github.com/octays/opskat/internal/model/entity/asset_entity/models";

// 终端 tab 的集成测试只关心页面布局，xterm 实例不需要真渲染。
vi.mock("@/components/k8s/K8sPodTerminal", () => ({
  K8sPodTerminal: function MockK8sPodTerminal() {
    return <div data-testid="k8s-pod-terminal" />;
  },
}));

const clusterInfo = {
  version: "1.34.1",
  platform: "linux/amd64",
  nodes: [],
  namespaces: [{ name: "default", status: "Active" }],
};

const namespaceResources = {
  namespace: "default",
  pods: 1,
  deployments: 0,
  services: 0,
  config_maps: 0,
  secrets: 0,
  pvcs: 0,
  service_accounts: 0,
};

function pod(name: string, status: string) {
  return {
    name,
    namespace: "default",
    status,
    node_name: "node-1",
    pod_ip: "10.0.0.1",
    age: "1m",
    ready: status === "Running" ? "1/1" : "0/1",
    restart_count: 0,
  };
}

function podDetail(name: string, image: string, extraContainers: { name: string; image: string }[] = []) {
  return {
    name,
    namespace: "default",
    status: "Running",
    node_name: "node-1",
    pod_ip: "10.0.0.1",
    host_ip: "192.168.0.1",
    creation_time: "2026-06-30T00:00:00Z",
    age: "1m",
    ready: "1/1",
    restart_count: 0,
    qos_class: "BestEffort",
    containers: [
      {
        name: "app",
        image,
        state: "Running",
        ready: true,
        restart_count: 0,
      },
      ...extraContainers.map((c) => ({
        name: c.name,
        image: c.image,
        state: "Running",
        ready: true,
        restart_count: 0,
      })),
    ],
    conditions: [],
    events: [],
    labels: {},
    annotations: {},
    yaml: `image: ${image}`,
  };
}

function assetWithID(ID: number) {
  return {
    ID,
    Name: "k8s",
    Type: "k8s",
    Config: '{"namespace":"default"}',
  } as asset_entity.Asset;
}

describe("K8sClusterPage refresh", () => {
  beforeEach(() => {
    vi.mocked(GetK8sClusterInfo).mockReset();
    vi.mocked(GetK8sNamespaceResources).mockReset();
    vi.mocked(GetK8sNamespacePods).mockReset();
    vi.mocked(GetK8sPodDetail).mockReset();
  });

  it("refreshes already-loaded pod lists from the cluster", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods)
      .mockResolvedValueOnce(JSON.stringify([pod("api-old", "Running")]) as never)
      .mockResolvedValueOnce(JSON.stringify([pod("api-new", "Pending")]) as never);

    render(<K8sClusterPage asset={assetWithID(99001)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await screen.findByText("api-old");

    await user.click(screen.getAllByRole("button", { name: "query.refreshTree" })[0]!);

    await waitFor(() => {
      expect(GetK8sNamespacePods).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByText("api-new")).toBeInTheDocument();
    expect(screen.queryByText("api-old")).not.toBeInTheDocument();
  });

  it("refreshes details for open pod tabs", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail)
      .mockResolvedValueOnce(JSON.stringify(podDetail("api", "example/api:old")) as never)
      .mockResolvedValueOnce(JSON.stringify(podDetail("api", "example/api:new")) as never);

    render(<K8sClusterPage asset={assetWithID(99002)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));
    await screen.findByText("example/api:old");

    await user.click(screen.getAllByRole("button", { name: "query.refreshTree" })[0]!);

    await waitFor(() => {
      expect(GetK8sPodDetail).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByText("example/api:new")).toBeInTheDocument();
    expect(screen.queryByText("example/api:old")).not.toBeInTheDocument();
  });

  it("shows container files as an expandable section on the pod detail page, not a separate tab", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail).mockResolvedValue(JSON.stringify(podDetail("api", "example/api:1")) as never);

    render(<K8sClusterPage asset={assetWithID(99003)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));

    // 容器文件与事件/条件/标签同页，默认折叠
    const section = await screen.findByText("asset.k8sPodFiles");
    expect(screen.queryByRole("button", { name: "asset.k8sFileDownloadAction" })).not.toBeInTheDocument();
    await user.click(section);
    expect(await screen.findByRole("button", { name: "asset.k8sFileDownloadAction" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "asset.k8sFileUploadAction" })).toBeInTheDocument();
    // 不再开单独的容器文件 tab
    expect(screen.queryByText("asset.k8sPodFiles: api")).not.toBeInTheDocument();
  });

  it("offers the container choice before opening a pod terminal tab (multi-container pod)", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail).mockResolvedValue(
      JSON.stringify(podDetail("api", "example/api:1", [{ name: "sidecar", image: "example/sidecar:1" }])) as never
    );

    render(<K8sClusterPage asset={assetWithID(99004)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));

    await user.click(await screen.findByRole("button", { name: /asset\.k8sPodTerminal/ }));

    // 先选容器：菜单列出全部容器，未选择前不开终端 tab
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("app")).toBeInTheDocument();
    expect(within(menu).getByText("sidecar")).toBeInTheDocument();
    expect(screen.queryByText("asset.k8sPodTerminal: api")).not.toBeInTheDocument();
  });

  it("keeps pod detail page state when switching inner tabs and back", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail).mockResolvedValue(JSON.stringify(podDetail("api", "example/api:1")) as never);

    render(<K8sClusterPage asset={assetWithID(99005)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));

    // 展开容器文件区块——组件内状态
    await user.click(await screen.findByText("asset.k8sPodFiles"));
    expect(await screen.findByRole("button", { name: "asset.k8sFileDownloadAction" })).toBeInTheDocument();

    // 切到概览再切回：详情页常挂隐藏，切走时组件不卸载（jsdom 不加载 Tailwind，
    // hidden 类不生效——以按钮仍在文档为准，若改回条件挂载这里会先消失）
    await user.click(screen.getAllByText("asset.k8sClusterOverview")[0]!);
    expect(screen.getByRole("button", { name: "asset.k8sFileDownloadAction" })).toBeInTheDocument();
    await user.click(screen.getAllByText("api")[0]!);
    expect(screen.getByRole("button", { name: "asset.k8sFileDownloadAction" })).toBeInTheDocument();
  });

  it("offers the container choice before opening a logs tab (multi-container pod)", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail).mockResolvedValue(
      JSON.stringify(podDetail("api", "example/api:1", [{ name: "sidecar", image: "example/sidecar:1" }])) as never
    );

    render(<K8sClusterPage asset={assetWithID(99006)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));

    await user.click(await screen.findByRole("button", { name: /asset\.k8sPodLogs/ }));

    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("app")).toBeInTheDocument();
    expect(within(menu).getByText("sidecar")).toBeInTheDocument();
    expect(screen.queryByText("asset.k8sPodLogs: api")).not.toBeInTheDocument();
  });

  it("integrates the container files section into the pod terminal tab", async () => {
    const user = userEvent.setup();
    vi.mocked(GetK8sClusterInfo).mockResolvedValue(JSON.stringify(clusterInfo) as never);
    vi.mocked(GetK8sNamespaceResources).mockResolvedValue(JSON.stringify(namespaceResources) as never);
    vi.mocked(GetK8sNamespacePods).mockResolvedValue(JSON.stringify([pod("api", "Running")]) as never);
    vi.mocked(GetK8sPodDetail).mockResolvedValue(JSON.stringify(podDetail("api", "example/api:1")) as never);

    render(<K8sClusterPage asset={assetWithID(99007)} />);

    const podLabels = await screen.findAllByText("asset.k8sPods");
    await user.click(podLabels[0]!);
    await user.click(await screen.findByText("api"));

    // 单容器 Pod：点击直接开终端 tab
    const sectionsBefore = (await screen.findAllByText("asset.k8sPodFiles")).length;
    await user.click(screen.getByRole("button", { name: /asset\.k8sPodTerminal/ }));
    expect(await screen.findByTestId("k8s-pod-terminal")).toBeInTheDocument();

    // 终端 tab 内集成了容器文件区块（DOM 序在详情页区块之后），展开即得表单
    const sections = await screen.findAllByText("asset.k8sPodFiles");
    expect(sections.length).toBe(sectionsBefore + 1);
    await user.click(sections[sections.length - 1]!);
    expect(await screen.findByRole("button", { name: "asset.k8sFileDownloadAction" })).toBeInTheDocument();
  });
});
