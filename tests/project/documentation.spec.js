import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  requiredDocuments,
  runtimeContractFiles,
  usesMutableImageExample,
  verifyDocs,
} from "../../scripts/verify-docs.mjs";

const root = path.resolve(import.meta.dirname, "../..");
const read = (file) => fs.readFileSync(path.join(root, file), "utf8");
const renderedMarkdown = (source) =>
  source
    .replace(/<!--[\s\S]*?-->/gu, "")
    .replace(/(?:```|~~~)[\s\S]*?(?:```|~~~)/gu, "")
    .replace(/`[^`\n]*`/gu, "");

const decodeNumericHtmlEntities = (value) =>
  value.replace(
    /&#(?:x([0-9a-f]+)|([0-9]+));?/giu,
    (reference, hexadecimal, decimal) => {
      const codePoint = Number.parseInt(
        hexadecimal ?? decimal,
        hexadecimal ? 16 : 10,
      );
      if (
        !Number.isSafeInteger(codePoint) ||
        codePoint === 0 ||
        codePoint > 0x10ffff ||
        (codePoint >= 0xd800 && codePoint <= 0xdfff)
      ) {
        return reference;
      }
      return String.fromCodePoint(codePoint);
    },
  );

const namedHtmlEntities = {
  amp: "&",
  apos: "'",
  gt: ">",
  lt: "<",
  quot: '"',
};
const nonVisibleHtmlEntityNames = new Set([
  "emsp",
  "ensp",
  "hairsp",
  "mediumspace",
  "negativemediumspace",
  "negativethickspace",
  "negativethinspace",
  "negativeverythinmathspace",
  "newline",
  "nbsp",
  "tab",
  "thinsp",
  "verythickmathspace",
  "verythinspace",
  "zerowidthspace",
]);
const decodeHtmlEntities = (value) =>
  decodeNumericHtmlEntities(value).replace(
    /&([a-z][a-z0-9]*);/giu,
    (reference, name) => {
      const normalizedName = name.toLowerCase();
      if (nonVisibleHtmlEntityNames.has(normalizedName)) return " ";
      return namedHtmlEntities[normalizedName] ?? reference;
    },
  );
const normalizeHtmlAltText = (value) =>
  decodeHtmlEntities(value)
    .replace(/&[a-z][a-z0-9]*;/giu, "")
    .replace(/[\p{White_Space}\p{Cf}]+/gu, "");
const hasVisibleHtmlText = (value) =>
  /[\p{L}\p{N}]/u.test(normalizeHtmlAltText(value));

const imageTags = (source) =>
  renderedMarkdown(source).match(/<img\b(?:[^<>"']|"[^"]*"|'[^']*')*>/giu) ??
  [];
const imageAttributes = (tag) => {
  const attributes = [];
  let remainder = tag.slice(4, tag.endsWith("/>") ? -2 : -1).trim();

  while (remainder) {
    const match = /^([^\s=/>]+)\s*=\s*(?:"([^"]*)"|'([^']*)')\s*/u.exec(
      remainder,
    );
    if (!match) return null;

    attributes.push({
      name: match[1].toLowerCase(),
      value: match[2] ?? match[3],
    });
    remainder = remainder.slice(match[0].length);
  }

  return attributes;
};

const hasEmbeddedReadmeImage = (source, asset) => {
  const expectedSource = `./assets/readme/${asset}`;
  return imageTags(source).some((tag) => {
    const attributes = imageAttributes(tag);
    if (!attributes) return false;

    const sources = attributes.filter(({ name }) => name === "src");
    const alternatives = attributes.filter(({ name }) => name === "alt");
    return (
      sources.length === 1 &&
      alternatives.length === 1 &&
      sources[0].value === expectedSource &&
      hasVisibleHtmlText(alternatives[0].value)
    );
  });
};

describe("documentation contract", () => {
  it("keeps the documentation graph complete and linkable", () => {
    expect(verifyDocs({ root })).toEqual([]);
    expect(requiredDocuments).toContain("docs/README.md");
  });

  it("distinguishes the current layered deployment contract from historical SQLite", () => {
    const baseline = read("docs/deployment-integration-baseline.md");

    for (const contract of [
      "Gateway、SubConverter、Linkvirel、Redis",
      "compose.yaml",
      "compose.shortlinks.yaml",
      "compose.managed.yaml",
      "deploy/versions.lock.json",
      "变量插值先于 profile 选择",
    ]) {
      expect(baseline).toContain(contract);
    }
  });

  it("keeps version examples aligned with the current immutable image contract", () => {
    const envExample = read(".env.example");
    const vps = read("docs/deployment-vps.md");

    expect(envExample).toContain(
      "# SUBWEB_IMAGE=docker.io/keleyaa/subweb@sha256:<64-hex-digest>",
    );
    expect(envExample).toContain(
      "# SUBCONVERTER_IMAGE=docker.io/keleyaa/subweb-subconverter@sha256:<64-hex-digest>",
    );
    expect(envExample).not.toMatch(/^#?\s*SUBWEB_IMAGE=.*:sha-/mu);
    expect(vps).toContain("subwebctl");
    expect(vps).not.toContain("/srv/releases/subweb-v1.0.4");
  });

  it.each([
    ["v1.2.3 tag", "docker.io/keleyaa/subweb:v1.2.3", true],
    ["latest tag", "ghcr.io/keleyaa/subweb:latest", true],
    ["sha tag", "docker.io/keleyaa/subweb:sha-deadbee", true],
    [
      "tag and digest ambiguity",
      `docker.io/keleyaa/subweb:v1.2.3@sha256:${"a".repeat(64)}`,
      true,
    ],
    [
      "Docker Hub digest",
      `docker.io/keleyaa/subweb@sha256:${"a".repeat(64)}`,
      false,
    ],
    [
      "GHCR digest",
      `ghcr.io/keleyaa/subweb@sha256:${"b".repeat(64)}`,
      false,
    ],
    [
      "registry-port digest",
      `registry.example:5000/repository/subweb@sha256:${"c".repeat(64)}`,
      false,
    ],
    [
      "documented placeholder",
      "docker.io/keleyaa/subweb@sha256:<64-hex-digest>",
      false,
    ],
  ])("validates the %s SUBWEB_IMAGE example", (_label, image, rejectsImage) => {
    expect(usesMutableImageExample(`# SUBWEB_IMAGE=${image}`)).toBe(rejectsImage);
  });

  it("documents exactly the approved deployment families and source lineage", () => {
    const readme = read("README.md");
    for (const name of ["本机源码", "Docker", "subwebctl"]) expect(readme).toContain(name);
    for (const source of [
      "stilleshan/subweb",
      "Aethersailor/SubConverter-Extended",
    ]) {
      expect(readme).toContain(source);
    }
    expect(readme).not.toMatch(/docker\s+(?:pull|run)[^\n]*:latest/iu);
  });

  it("does not document an unmaintained legacy image as a rollback artifact", () => {
    const thirdPartySources = read("docs/third-party-sources.md");

    expect(thirdPartySources).toContain("不提供已维护的镜像 digest 或 rollback manifest");
    expect(thirdPartySources).not.toContain("v1.13.0 digest 只保留在回滚说明中");
  });

  it("distinguishes external proxy hosts for both short-link deployment profiles", () => {
    const deployment = read("docs/deployment.md");
    const docker = read("docs/deployment-docker.md");

    for (const document of [deployment, docker]) {
      expect(document).toContain(
        "短链启用时外层反向代理转发 `APP_DOMAIN`、`API_DOMAIN` 和 `SHORT_DOMAIN`",
      );
      expect(document).toContain(
        "短链关闭时不设置 `SHORT_DOMAIN` 或短链路由，外层反向代理只转发 `APP_DOMAIN` 和 `API_DOMAIN`",
      );
    }
  });

  it("does not present retired runtime paths as supported documentation", () => {
    const currentDocs = [
      "README.md",
      "docs/architecture.md",
      "docs/architecture-prd.md",
      "docs/configuration.md",
      "docs/deployment.md",
      "docs/deployment-docker.md",
      "docs/deployment-local.md",
      "docs/deployment-nginx.md",
      "docs/deployment-vps.md",
      "docs/maintenance.md",
      "docs/operations.md",
      "docs/security.md",
      "docs/validation/docker-integration.md",
      "docs/validation/local-dev.md",
    ]
      .map(read)
      .join("\n");

    for (const retired of [
      "Dockerfile.simple",
      "compose.hardened.yaml",
      "verify:simple",
      "合并容器",
      "六服务生产拓扑",
      "独立 Request Policy",
    ]) {
      expect(currentDocs).not.toContain(retired);
    }
  });

  it("keeps runnable commands and ignored runtime data explicit", () => {
    const readme = read("README.md");
    const local = read("docs/deployment-local.md");
    const docker = read("docs/deployment-docker.md");
    const maintenance = read("docs/maintenance.md");

    for (const document of [readme, local, docker]) {
      expect(document).toContain(
        "git clone https://github.com/keleyaa/subweb.git",
      );
      expect(document).toContain("cd subweb");
    }
    for (const command of [
      "npm run dev",
      "npm run dev:status",
      "npm run dev:stop",
      "npm run verify:local",
    ]) {
      expect(local).toContain(command);
    }
    for (const command of [
      "./subwebctl init",
      "./subwebctl up",
      "./subwebctl doctor",
      "./subwebctl status",
      "./subwebctl logs",
      "./subwebctl down",
      "./subwebctl backup",
      "./subwebctl restore",
      "./subwebctl upgrade --version vX.Y.Z",
      "compose.yaml",
      "compose.shortlinks.yaml",
      "compose.managed.yaml",
    ]) {
      expect(docker).toContain(command);
    }
    expect(docker).toContain("`cat .env`");
    expect(local).toContain("http://127.0.0.1:5173/");
    expect(local).toContain("compose.dev.yaml");
    expect(local).toContain("redis-data");
    for (const ignored of [".env", ".runtime/", "dist/", "test-results/"]) {
      expect(maintenance).toContain(ignored);
    }
  });

  it("applies the security header snippet in the external TLS proxy example", () => {
    const documentation = read("docs/deployment-nginx.md");
    expect(documentation).toContain("nginx/snippets/security-headers.conf");
    expect(documentation).toContain(
      "include /etc/nginx/snippets/security-headers.conf",
    );
  });

  it("documents the production logging privacy and retention contract", () => {
    const security = read("docs/security.md");
    const operations = read("docs/operations.md");
    const architecture = read("docs/architecture.md");

    for (const document of [security, operations, architecture]) {
      expect(document).toContain("Asia/Shanghai");
      expect(document).toContain("短码");
    }
    for (const text of ["10m", "最多 `3` 个文件", "verify-unified-stack.sh"]) {
      expect(operations).toContain(text);
    }
    expect(security).toContain("清除有效 capability");
    expect(security).toContain("Authorization");
    expect(security).toContain("持有即可访问");
    expect(security).toContain("SSRF");
    expect(security).toContain("IP_HASH_SECRET");
    expect(security).toContain("Redis");
    expect(architecture).toContain("Go Gateway");
    expect(architecture).toContain("四服务");
    expect(architecture).toContain("两服务");
  });

  it("audits every runtime workflow and production safety contract", () => {
    expect(runtimeContractFiles).toContain(".github/workflows/local-dev.yml");
    const production = read("docs/deployment-docker.md");
    const operations = read("docs/operations.md");
    for (const contract of [
      "`.env` 是权限 `0600` 的普通文件",
      "down` 停止服务并移除容器，不使用 `--volumes`",
      "Redis RDB 一致性快照",
    ]) {
      expect(`${production}\n${operations}`).toContain(contract);
    }
  });

  it("rejects stale runtime versions and retired current-service claims", () => {
    const currentDocs = [
      ...requiredDocuments.filter(
        (file) =>
          ![
            "docs/rollback-v1.md",
            "docs/validation/linkvirel-spike.md",
          ].includes(file),
      ),
      ".env.example",
      ".github/workflows/docker-build-release.yml",
    ]
      .map(read)
      .join("\n");

    expect(currentDocs).not.toMatch(
      /(?:Redis\s*v?\s*8(?:\.\d+)?|redis\s*:\s*8|8\.10\.1|两个 MyUrls 服务|two MyUrls services|myurls-app|myurls-short|双上游 Compose)/iu,
    );
  });

  it("keeps the product-first story and local interface proof explicit", () => {
    const readme = read("README.md");

    for (const text of [
      "自托管订阅转换与可选短链发行服务",
      "只有 Gateway 绑定宿主机回环端口",
      "Graphite Studio",
      "assets/readme/command-interface.png",
      "npm run verify:ci",
      "docs/validation/docker-integration.md",
      "docs/validation/interface.md",
      "docs/README.md",
      "生产部署使用不可变镜像 digest",
      "SHORT_LINKS_ENABLED",
    ]) {
      expect(readme).toContain(text);
    }
    expect(readme).not.toContain("assets/readme/security-architecture.svg");
  });

  it("embeds the current interface as a descriptive local HTML image", () => {
    const readme = read("README.md");

    expect(hasEmbeddedReadmeImage(readme, "command-interface.png")).toBe(true);
    expect(hasEmbeddedReadmeImage(readme, "security-architecture.svg")).toBe(false);
  });

  it("keeps the immutable release contract in deployment documentation", () => {
    const policyDocuments = [
      "README.md",
      "docs/deployment-docker.md",
      "docs/architecture.md",
      "docs/maintenance.md",
      "docs/operations.md",
      "docs/security.md",
      "docs/third-party-sources.md",
      "deploy/subconverter/README.md",
    ];
    for (const file of policyDocuments) {
      const source = read(file);
      expect(source, file).toContain("锁定");
      expect(source, file).not.toMatch(/docker\s+(?:pull|run)[^\n]*:latest/iu);
    }
    expect(read("docs/operations.md")).toContain("外部 TLS");
  });
});
