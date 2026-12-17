"""Exercise the built console in Chromium with local, deterministic API responses."""

import pathlib
import re
import unittest
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

DIST = pathlib.Path(__file__).resolve().parents[1] / "web" / "dist"
ORIGIN = "https://console.invalid/"
ROUTING = "services/detail?id=s&tab=routing"
SITE = dict(id="s", name="Demo", enabled=True, httpPort=80, httpsPort=0,
            domains=["demo.test"], routes=[dict(path="/", target="http://draft.test", timeoutSeconds=60)],
            nodeIds=["n"], redirectHttps=False)
NODE = dict(id="n", name="Node", status="online", capabilities=["log-structured", "log-page", "log-follow"],
            desiredRevision=1, appliedRevision=1, attemptedRevision=1, os="linux", arch="amd64", version="v1.0.0")
MONITOR = dict(id="a", name="Alpha", status="up", type="http", siteId="s", domain="demo.test",
               url="http://demo.test", channelIds=[], beats=[])


class Console(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not (DIST / "index.html").is_file():
            raise RuntimeError("Build web/dist first with npm --prefix web run build")
        runtime = sync_playwright().start()
        cls.addClassCleanup(runtime.stop)
        cls.browser = runtime.chromium.launch()
        cls.addClassCleanup(cls.browser.close)

    def setUp(self):
        self.site, self.node = SITE.copy(), NODE.copy()
        self.geo_rules = []
        self.streams = []
        self.nginx_releases, self.nginx_reads = [], 0
        self.targets = ["n"]
        self.monitors = [MONITOR, dict(MONITOR, id="b", name="Beta", status="down")]
        self.errors, self.writes = [], []
        self.page = self.browser.new_page(viewport={"width": 1366, "height": 768})
        self.addCleanup(self.page.close)
        self.page.set_default_timeout(5000)
        self.page.route("**/*", self.route)
        self.page.on("pageerror", lambda error: self.errors.append(str(error)))

    def tearDown(self):
        self.assertEqual(self.errors, [])

    def route(self, route):
        request = route.request
        url = urlsplit(request.url)
        if url.hostname != "console.invalid":
            return route.abort()
        if not url.path.startswith("/api/"):
            asset = (DIST / (url.path.lstrip("/") or "index.html")).resolve()
            if asset.is_relative_to(DIST) and asset.is_file():
                return route.fulfill(path=asset)
            return route.abort()
        path = url.path.removeprefix("/api/")
        params = parse_qs(url.query)
        if request.method != "GET":
            self.writes.append((request.method, path, request.post_data_json))
        data = []
        if path == "session":
            data = dict(username="Tester", version="console-test")
        elif path == "tags":
            data = dict(tags=[], assignments=dict(site={}, upstream={}))
        elif path == "services":
            data = [self.site, dict(SITE, name="Other", id="t", domains=["other.test"])]
        elif path == "services/s":
            if request.method == "PUT":
                self.site.update(request.post_data_json)
            data = self.site
        elif path in ("services/deployments", "services/s/deployments"):
            summary = path == "services/deployments"
            applied = dict(enabled=True, domains=SITE["domains"]) if summary else dict(
                SITE, routes=[dict(path="/", upstreamId="old")])
            row = dict(nodeId="n", nodeName="Node", nodeStatus="online", assigned=True, status="draft",
                       desiredRevision=2, appliedRevision=1, appliedPresent=True, desiredPresent=True,
                       draftMatchesApplied=False, draftMatchesDesired=False, appliedSite=applied, desiredSite=applied)
            if not summary:
                row["appliedUpstreams"] = [dict(id="old", servers=[dict(address="old.test:8000")])]
            result = dict(serviceId="s", enabled=True, deployments=[row])
            data = [result] if summary else result
        elif path == "services/s/preview":
            data = dict(config="include /local/entry;", desiredConfig="include /local/entry;",
                        comparisonWarning="本地引用 /local/entry 的内容不可比")
        elif path == "geo-rules":
            if request.method == "POST":
                data = dict(request.post_data_json, id="region_a", count=100)
                self.geo_rules.append(data)
            else:
                data = dict(ready=True, rules=self.geo_rules, protectedHosts=["other.test"])
        elif path == "network-lists":
            item = dict(id="geo", name="地区名单", regions=["CN/Guangdong"],
                        size=270016, count=13402, digest="abc", updated="2026-12-17T00:00:00Z")
            data = item if request.method == "POST" else [item]
        elif path == "nodes":
            data = [self.node]
        elif path in ("streams", "streams/forward"):
            if request.method == "POST":
                self.streams.append(dict(request.post_data_json, id="forward"))
            elif request.method == "PUT":
                self.streams[0] = request.post_data_json
            elif request.method == "DELETE":
                self.streams.clear()
            data = self.streams
        elif path == "nodes/n":
            data = self.node
        elif path == "nodes/n/preview":
            lines = ["# line " + str(i) for i in range(499)]
            data = dict(config="\n".join(lines + ["deny all;", "allow 192.0.2.1;"]),
                        desiredConfig="\n".join(lines + ["allow 192.0.2.1;", "deny all;"]))
        elif path == "nodes/n/update":
            self.node.update(upgradeAttempt="u", expectedVersion="v3.0.0", releaseId="r3", upgradeStatus="pending")
            data = self.node
        elif path == "releases":
            data = [dict(id=f"r{i}", version=f"v{i}.0.0", os="linux", arch="amd64", size=1024) for i in (3, 2)]
        elif path == "nginx/openresty":
            data = dict(running=False, platforms={})
        elif path == "nginx/releases" and request.method == "GET":
            self.nginx_reads += 1
            data = self.nginx_releases
        elif path == "publish/status":
            if params.get("view") == ["summary"]:
                data = dict(failed=0, syncing=1, offline=0)
            else:
                data = [dict(nodeId=node, nodeName="Node " + node, nodeStatus="online",
                             action="publish", desiredRevision=1, appliedRevision=1,
                             changes=[dict(siteId="s", name="Demo", kind="updated",
                                           details=["地区访问控制" if self.geo_rules else "路由或上游"])])
                        for node in self.targets]
        elif path == "publish":
            data = {"revisions": {node: 2 for node in request.post_data_json["nodeIds"]}}
        elif path == "uptime/monitors":
            data = self.monitors
        elif path.endswith("/history"):
            data = dict(incidents=[], buckets=[], recent=[])
        elif path == "blacklist/auto":
            data = dict(policy=dict(mode="off", rules=[], exempt=[]), events=[])
        elif path == "blacklist":
            data = dict(rules=[], protectedHosts=[])
        elif path == "logs/query":
            data = dict(entries=[dict(time="2026-12-10T00:00:00Z", kind="access", host="demo.test",
                                      status=200, path="/ok", client="192.0.2.1")])
        elif request.method != "GET":
            self.errors.append("Unexpected write to " + path)
            return route.fulfill(status=400, json={"error": "Unexpected write"})
        return route.fulfill(json=data)

    def open(self, fragment):
        self.page.goto(ORIGIN + "#" + fragment)
        expect(self.page.locator(".workspace")).to_be_visible()

    def button(self, name):
        return self.page.get_by_role("button", name=name, exact=True)

    def open_auto_ban(self):
        self.node["capabilities"] = ["auto-ban", "auto-ban-scope", "ip-blacklist"]
        settings = dict(policy=dict(mode="off", rules=[], exempt=[]), events=[])

        def policy(route):
            if route.request.method == "PUT":
                settings["policy"] = route.request.post_data_json
                return route.fulfill(json=settings["policy"])
            route.fulfill(json=settings)

        self.page.route("**/api/blacklist/auto", policy)
        self.open("security?tab=blacklist")
        self.page.get_by_role("tab", name="自动封禁", exact=True).click()
        self.button("自动封禁设置").click()
        self.button("添加触发规则").click()
        return settings

    def test_security_overview_and_presets(self):
        self.node["capabilities"] = ["auto-ban", "auto-ban-scope", "auto-ban-scan"]
        self.open("security")
        self.page.get_by_label("搜索服务或域名").fill("demo.test")
        self.page.get_by_role("link", name="配置防护").click()
        expect(self.page.get_by_label("按来源 IP 限流")).to_be_in_viewport()
        self.open("security?tab=auto")
        self.button("使用预设 · 敏感文件探测").click()
        expect(self.page.get_by_label("运行模式")).to_have_value("observe")
        expect(self.page.get_by_label("不同路径数")).to_have_value("3")
        self.page.get_by_label("作用范围", exact=True).select_option("global")
        self.button("＋ 批量 404 扫描").click()
        self.page.get_by_label("作用范围", exact=True).last.select_option("global")
        expect(self.page.get_by_label("不同路径数").last).to_have_value("20")
        expect(self.page.get_by_label("失败状态码")).to_have_count(0)
        self.button("保存设置").click()
        expect(self.page.locator(".arco-modal")).to_have_count(0)
        self.assertEqual(self.writes[-1][0:2], ("PUT","blacklist/auto"))
        self.assertEqual([r["scan"] for r in self.writes[-1][2]["rules"]], ["sensitive", "scan404"])
        self.assertEqual([r["minutes"] for r in self.writes[-1][2]["rules"]], [480, 480])
        self.assertEqual(self.writes[-1][2]["mode"], "observe")

    def test_auto_ban_machine_and_global_scopes(self):
        self.page.route("**/api/nodes?view=summary", lambda route: route.fulfill(json=[
            self.node, dict(self.node, id="b", name="Backup"), dict(self.node, id="c", name="Cache")]))
        settings = self.open_auto_ban()
        scope = self.page.get_by_label("作用范围", exact=True)
        expect(scope).to_have_value("nodes")
        expect(self.page.get_by_label("路径前缀")).to_have_value("/")
        expect(self.button("保存设置")).to_be_disabled()
        self.page.get_by_label("作用机器").click()
        self.page.get_by_role("option", name="Backup").click()
        self.page.get_by_role("option", name="Cache").click()
        self.button("保存设置").click()
        expect(self.page.get_by_role("row").filter(has_text="Backup")).to_contain_text("Cache")
        rule = settings["policy"]["rules"][0]
        self.assertEqual((rule["scope"], rule["nodeIds"], rule["path"]), ("nodes", ["b", "c"], "/"))
        self.assertFalse(rule.get("siteId") or rule.get("domain"))
        self.button("自动封禁设置").click()
        scope.select_option("global")
        expect(self.page.get_by_label("路径前缀")).to_have_value("/")
        self.button("保存设置").click()
        expect(self.page.get_by_role("row").filter(has_text="所有机器")).to_be_visible()
        rule = settings["policy"]["rules"][0]
        self.assertEqual(rule["scope"], "global")
        self.assertFalse(rule.get("nodeIds") or rule.get("siteId") or rule.get("domain"))

    def test_auto_ban_observation_and_release(self):
        blocked = dict(id="auto1", automatic=True, domain="demo.test", siteId="s", cidr="203.0.113.4/32")
        released = []

        def release(route):
            released.append(route.request.method)
            route.fulfill(json=dict(revisions=dict(n=2)))

        self.page.route("**/api/blacklist/auto/auto1/release", release)
        self.page.route("**/api/blacklist", lambda route: route.fulfill(json=dict(
            rules=[] if released else [blocked], machines={}, protectedHosts=[])))
        settings = self.open_auto_ban()
        expect(self.page.get_by_label("运行模式")).to_have_value("observe")
        self.page.get_by_label("作用范围", exact=True).select_option("domain")
        self.page.get_by_label("服务", exact=True).select_option("s")
        self.page.get_by_label("客户端来源").select_option("direct")
        self.page.get_by_label("路径前缀").fill("/login")
        self.page.get_by_label("豁免 IP 或 CIDR").fill("192.0.2.1, 198.51.100.0/24")
        self.button("保存设置").click()
        expect(self.page.get_by_text("300 秒内 10 次")).to_be_visible()
        self.assertEqual(settings["policy"]["mode"], "observe")
        self.assertEqual(settings["policy"]["rules"][0]["scope"], "domain")
        self.assertEqual(settings["policy"]["rules"][0]["codes"], [401])
        self.assertEqual(settings["policy"]["exempt"], ["192.0.2.1", "198.51.100.0/24"])
        self.page.get_by_role("tab", name="IP 黑名单", exact=True).click()
        self.button("提前解封").click()
        self.button("确认解封").click()
        expect(self.page.get_by_text("暂无黑名单规则")).to_be_visible()
        self.assertEqual(released, ["POST"])

    def test_stream_draft(self):
        self.node["capabilities"] = ["stream-tcp"]
        self.open("streams")
        self.button("新建转发").click()
        self.page.get_by_label("入口名称").fill("Forward")
        self.page.get_by_label("转发协议").select_option("udp")
        expect(self.button("保存草稿")).to_be_disabled()
        self.page.get_by_label("转发协议").select_option("tcp")
        self.page.get_by_label("监听端口").fill("1234")
        self.page.get_by_label("后端地址").fill("127.0.0.1:9000")
        self.button("保存草稿").click()
        expect(self.page.get_by_text("127.0.0.1:1234")).to_be_visible()
        self.button("编辑").click()
        self.page.get_by_label("监听端口").fill("5678")
        self.button("保存草稿").click()
        expect(self.page.get_by_text("127.0.0.1:5678")).to_be_visible()
        self.button("删除").click()
        self.button("删除草稿").click()
        expect(self.page.get_by_text("暂无四层入口")).to_be_visible()
        self.assertEqual([row[0] for row in self.writes], ["POST", "PUT", "DELETE"])

    def test_saved_editor_can_leave(self):
        self.open(ROUTING)
        for action in ("保存", "保存草稿", "保存并立即发布"):
            self.button("编辑配置").click()
            if action == "保存":
                self.page.get_by_label("服务名称").fill("Renamed")
            else:
                domain = "draft.test" if action == "保存草稿" else "review.test"
                self.page.get_by_label("绑定域名").fill("demo.test\n" + domain)
            self.button(action).click()
            expect(self.page).to_have_url(ORIGIN + "#" + ROUTING)
            expect(self.page.get_by_label("服务名称")).to_have_count(0)
            expect(self.page.get_by_text("放弃更改？")).to_have_count(0)
            if action == "保存并立即发布":
                expect(self.page.locator(".arco-modal")).to_have_count(1)
                expect(self.button("确认发布")).to_be_enabled()
        self.assertEqual([row[0] for row in self.writes], ["PUT", "PUT", "PUT"])
        self.assertEqual(self.site["name"], "Renamed")
        self.assertIn("review.test", self.site["domains"])

    def test_geo_rule_editor(self):
        self.open("security")
        self.page.get_by_role("tab", name="地区访问控制").click()
        self.button("新建规则").click()
        self.button("全局").click()
        self.button("白名单 · 仅允许").click()
        expect(self.page.get_by_label("未识别 IP")).to_have_value("block")
        self.page.get_by_label("拦截响应").select_option("444")
        expect(self.page.get_by_text("使用 444 前", exact=False)).to_be_visible()
        self.page.get_by_label("拦截响应").select_option("403")
        self.button("指定服务").click()
        self.page.get_by_role("combobox", name="指定服务").click()
        expect(self.page.get_by_text("Other · other.test")).to_have_count(0)
        self.page.get_by_text("Demo · demo.test", exact=True).click()
        search = self.page.get_by_role("combobox", name="国家或地区").get_by_role("textbox")
        for name in ("美国", "中国大陆", "广东"):
            search.fill(name)
            self.page.locator(".arco-select-option").filter(has_text=name+" · ").click()
        search.press("Escape")
        self.button("保存并查看发布").click()
        expect(self.button("确认发布")).to_be_enabled()
        self.assertEqual(self.writes, [("POST", "geo-rules", dict(
            regions=["US", "CN", "CN/Guangdong"],
            policy=dict(scope="site", target="s", mode="allow", blockUnknown=True, drop=False)))])
        self.button("确认发布").click()
        expect(self.page.locator(".arco-modal")).to_have_count(0)
        self.assertEqual(self.writes[-1], ("POST", "publish", {"nodeIds": ["n"]}))

    def test_http_protection(self):
        self.node["capabilities"] = ["http-protection", "limit-req", "ip-blacklist"]
        self.open("alerts?tab=settings&section=networks")
        self.button("新建数据集").click()
        self.page.get_by_label("数据集名称").fill("地区名单")
        self.page.locator(".arco-modal textarea").fill("CN/Guangdong")
        self.button("生成数据集").click()
        expect(self.page.locator(".arco-modal")).to_have_count(0)
        self.assertEqual(self.writes[-1][2], dict(name="地区名单", regions=["CN/Guangdong"]))
        self.open(ROUTING + "&edit=1")
        self.page.locator("summary").filter(has_text="HTTP 防护与维护页").click()
        self.page.get_by_label("按来源 IP 限流").check()
        self.page.get_by_label("每秒次数").fill("42")
        self.button("添加条件").click()
        self.page.get_by_label("匹配文字").fill("unwanted-bot")
        self.page.get_by_label("地区名单").check()
        self.page.get_by_label("启用维护页").check()
        self.page.get_by_label("例外路径前缀").fill("/health\n")
        self.button("保存草稿").click()
        expect(self.page).to_have_url(ORIGIN + "#" + ROUTING)
        protection = self.site["protection"]
        self.assertEqual(protection["lists"], [dict(id="geo")])
        self.assertEqual(protection["maintenance"]["except"], ["/health"])
        self.assertEqual(protection["rate"]["rps"], 42)
        self.assertTrue(protection["rate"]["observe"])
        self.assertEqual(protection["blocks"][0]["value"], "unwanted-bot")

    def test_origin_probe_and_tls_draft(self):
        self.node["capabilities"] = ["upstream-probe", "origin-tls"]
        self.site.update(routes=[dict(path="/", target="https://origin.test")])
        probes = []

        def probe(route):
            probes.append(route.request.post_data_json)
            route.fulfill(json=dict(target="https://origin.test/", host="demo.test",
                                    steps=[dict(stage="HTTP", detail="HEAD · HTTP 302", millis=3)]))

        self.page.route("**/api/upstreams/probe", probe)
        self.open(ROUTING + "&edit=1")
        self.page.get_by_text("上游连接测试", exact=True).click()
        self.page.get_by_label("发送 HTTP HEAD").check()
        self.button("测试连接").click()
        expect(self.page.get_by_text("HEAD · HTTP 302", exact=True)).to_be_visible()
        self.assertEqual(probes, [dict(siteId="s", routeIndex=0, nodeId="n", serverIndex=0, head=True)])
        self.page.get_by_label("校验 HTTPS 回源证书").check()
        self.page.get_by_label("后端证书期望域名").fill("origin.test")
        self.page.get_by_label("握手时发送期望域名作为 SNI").uncheck()
        expect(self.button("测试连接")).to_have_count(0)
        self.button("保存草稿").click()
        expect(self.button("编辑配置")).to_be_visible()
        self.assertEqual(self.site["routes"][0]["originTls"], dict(serverName="origin.test", disableSni=True))

    def test_upstream_probe_uses_node_override(self):
        self.node["capabilities"] = ["upstream-probe", "origin-tls"]
        group = dict(id="u", name="Origin", scheme="https", algorithm="round_robin",
                     servers=[dict(address="default.test:443")],
                     nodeServers=dict(n=[dict(address="custom.test:8443")]))
        self.page.route("**/api/upstreams", lambda route: route.fulfill(json=[group]))
        self.open("upstreams")
        self.button("Origin").click()
        self.page.get_by_text("上游连接测试", exact=True).click()
        expect(self.page.get_by_label("测试后端")).to_contain_text("custom.test:8443")
        self.page.get_by_label("校验 HTTPS 回源证书").check()
        expect(self.page.get_by_label("后端证书期望域名")).to_be_visible()
        expect(self.page.get_by_label("握手时发送期望域名作为 SNI")).to_be_checked()

    def test_back_keeps_unsaved_input_until_discard(self):
        self.open(ROUTING)
        self.button("编辑配置").click()
        self.page.get_by_label("服务名称").fill("Unsaved")
        self.page.go_back()
        self.button("继续编辑").click()
        expect(self.page.get_by_label("服务名称")).to_have_value("Unsaved")
        self.button("取消").click()
        self.button("放弃更改").click()
        expect(self.button("编辑配置")).to_be_visible()
        self.assertFalse(self.writes)

    def test_topology_layouts_and_zoom(self):
        p = self.page
        site = dict(SITE, nodeIds=["n", "b"], routes=[dict(path="/", upstreamId="pool"),
                                                      dict(path="/images", upstreamId="pool")])
        group = dict(id="pool", name="Pool", algorithm="round_robin", servers=[dict(address="a.test:80")],
                     nodeServers={"b": [dict(address="b.test:8080")]})
        reports = [dict(id="s", nodeId=n, requests=k, bytes=k*100, sampleCount=1, errors4xx=0,
                        errors5xx=int(n == "b"), avgLatencyMs=1) for n, k in [("n", 3), ("b", 8)]]
        p.route("**/api/services?*", lambda r: r.fulfill(json=[site]))
        p.route("**/api/nodes?*", lambda r: r.fulfill(json=[NODE, dict(NODE, id="b", name="East")]))
        p.route("**/api/upstreams", lambda r: r.fulfill(json=[group]))
        p.route("**/api/reports?*group=topology", lambda r: r.fulfill(json=reports))
        self.open("topology")
        info = p.locator(".flow-info")
        expect(p.locator(".flow-summary")).to_contain_text("11 次请求")
        targets = p.locator(".level-3")
        expect(targets).to_have_count(2)
        targets.last.hover()
        expect(p.locator(".flow-scene > svg > path.lit")).to_have_count(3)
        expect(info.locator("h2")).to_have_text("Demo")
        targets.last.click()
        expect(info).to_contain_text("b.test:8080")
        expect(info).to_contain_text("/images")
        expect(info).not_to_contain_text("a.test")
        p.locator(".level-2").last.click()
        expect(info).to_contain_text("East")
        mode = p.get_by_label("拓扑布局")
        for name in ("vertical", "radial", "sankey", "sun", "map", "bubbles", "tree"):
            mode.select_option(name)
            board = p.locator(".mode-" + name)
            expect(board).to_be_visible()
            expect(info).to_contain_text("East")
            expect(board.locator(".flow-node, .flow-shape").first).to_be_visible()
            if name == "sankey":
                expect(board).to_contain_text("11 次")
                p.get_by_label("流量指标").select_option("bytes")
                expect(board).to_contain_text("800 B")
            p.wait_for_function("""selector => {
                const e = document.querySelector(selector)
                return e && e.scrollWidth <= e.clientWidth + 1 && e.scrollHeight <= e.clientHeight + 1
            }""", arg=".mode-" + name + " .flow-viewport")
            wheel = """(el, ctrl) => !el.dispatchEvent(new WheelEvent('wheel', {
                ctrlKey: ctrl, deltaY: -100, bubbles: true, cancelable: true
            }))"""
            self.assertTrue(board.locator(".flow-scene > svg").evaluate(wheel, True))
            expect(p.get_by_title("适应画布")).to_have_attribute("aria-pressed", "false")
            self.assertFalse(board.evaluate(wheel, False))
            self.assertFalse(info.evaluate(wheel, True))
            p.get_by_title("适应画布").click()
        p.get_by_title("1:1 原始大小").click()
        expect(p.locator(".flow-zoom span")).to_have_text("100%")
        viewport = p.locator(".flow-viewport").bounding_box()
        x = round(viewport["x"] + viewport["width"] * .65)
        p.mouse.move(x, viewport["y"] + viewport["height"] / 2)
        scene = p.locator(".flow-scene")
        before = scene.bounding_box()
        p.keyboard.down("Control")
        p.mouse.wheel(0, -100)
        expect(p.locator(".flow-zoom span")).to_have_text("120%")
        after = scene.bounding_box()
        self.assertAlmostEqual(x - before["x"], (x - after["x"]) / 1.2, delta=1)
        p.mouse.wheel(0, 100)
        p.keyboard.up("Control")
        expect(p.locator(".flow-zoom span")).to_have_text("100%")
        p.get_by_title("放大").click()
        expect(p.locator(".flow-zoom span")).to_have_text("120%")
        p.get_by_title("适应画布").click()
        self.button("全屏").click()
        self.button("退出全屏").click()
        self.button("仅异常").click()
        expect(p.locator(".level-2")).to_have_count(1)
        expect(p.locator(".flow-summary")).to_contain_text("8 次请求")
        self.button("仅异常").click()
        p.get_by_label("搜索链路").fill("b.test")
        expect(p.locator(".level-1")).to_have_count(1)
        expect(info).to_contain_text("East")
        self.button("脱敏").click()
        expect(p.locator(".tree-page")).not_to_contain_text("demo.test")
        expect(p.locator(".tree-page")).not_to_contain_text("East")
        self.button("取消脱敏").click()
        self.button("全部收起").click()
        expect(targets).to_have_count(0)
        self.button("全部展开").click()
        expect(targets).to_have_count(2)
        p.set_viewport_size({"width": 390, "height": 844})
        expect(p.locator(".flow-zoom span")).not_to_have_text("100%")
        self.assertTrue(p.locator(".workspace").evaluate("e => e.scrollWidth <= e.clientWidth"))
        self.button("域名视图").click()
        expect(p.get_by_label("搜索拓扑域名")).to_be_visible()
        self.assertFalse(self.writes)

    def test_null_routes_and_custom_save(self):
        self.site.update(routes=None, routeKinds=[], managedIngress=dict(http="location / { return 200; }"))
        self.open("services")
        expect(self.page.locator(".service-inventory")).to_contain_text("Demo")
        self.open("topology")
        expect(self.page.locator(".topology-page")).to_contain_text("demo.test")
        self.open("upstreams")
        expect(self.page.get_by_label("搜索上游组")).to_be_visible()
        self.open(ROUTING + "&edit=1")
        self.page.get_by_label("HTTP 自定义 Nginx 配置").fill("location / { return 204; }")
        self.button("保存草稿").click()
        expect(self.button("编辑配置")).to_be_visible()
        self.assertEqual(self.site["routes"], [])
        self.assertIn("204", self.site["managedIngress"]["http"])

    def test_publish_batch(self):
        self.targets.append("b")
        self.page.clock.install()
        self.open("nodes?tab=publish")
        self.button("发布全部变更（2）").click()
        modal = self.page.locator(".arco-modal")
        confirm = modal.get_by_role("button", name="确认发布")
        expect(confirm).to_be_enabled()
        expect(modal).to_contain_text("Demo（路由或上游）")
        confirm.click()
        expect(modal).to_have_count(0)
        self.assertEqual(self.writes, [("POST", "publish", {"nodeIds": ["n", "b"]})])

    def test_machine_publish_header_alignment(self):
        self.open("nodes/detail?id=n&tab=publish")
        detail = self.page.locator(".node-detail")
        expect(detail.locator(".panel-head")).to_be_visible()
        for width in (1740, 390):
            with self.subTest(width=width):
                self.page.set_viewport_size(dict(width=width, height=900))
                header = detail.locator(".sticky-detail-header").bounding_box()
                panel = detail.locator(".panel").bounding_box()
                self.assertEqual(header["x"], panel["x"])
                self.assertEqual(header["width"], panel["width"])
                self.assertEqual(detail.locator(".report-back").bounding_box()["x"],
                                 detail.locator(".panel-head h2").bounding_box()["x"])

    def test_machine_confirmation_shares_poll(self):
        self.page.clock.install()
        reads = []
        self.page.on("request", lambda r: reads.append(r.url) if "/api/publish/status?nodeId=n" in r.url else None)
        self.open("nodes/detail?id=n&tab=publish")
        self.button("确认发布").click()
        confirm = self.page.locator(".arco-modal").get_by_role("button", name="确认发布")
        expect(confirm).to_be_enabled()
        self.assertEqual(len(reads), 1)
        self.page.clock.fast_forward(5100)
        expect(confirm).to_be_enabled()
        self.assertEqual(len(reads), 2)

    def test_large_and_local_previews(self):
        self.open("nodes?tab=publish&publishCenter=1")
        self.button("查看差异").click()
        drawer = self.page.locator(".arco-drawer")
        expect(drawer).to_contain_text("有变更，已折叠")
        for title in ("变更前原文", "变更后原文"):
            drawer.get_by_text(title).click()
        expect(drawer.locator("pre")).to_have_count(2)
        self.open("services/detail?id=s&tab=deploy")
        self.button("对比配置").click()
        expect(self.page.locator(".workspace")).to_contain_text("内容不可比")
        expect(self.page.locator(".workspace")).not_to_contain_text("配置文本一致")

    def test_domain_targets(self):
        self.open("services?view=domains&range=90d")
        table = self.page.locator(".domain-inventory")
        expect(table).to_contain_text("草稿目标")
        expect(table.locator('a[href^="#logs?"]').first).to_have_attribute("href", re.compile("minutes=129600"))
        table.get_by_text(re.compile("逐机查看生效目标")).click()
        expect(self.page).to_have_url(re.compile(r"[?&]range=90d"))
        expect(self.page.locator(".workspace")).to_contain_text("old.test:8000")
        expect(self.page.locator(".workspace")).to_contain_text("draft.test")

    def test_domain_query_reset(self):
        self.open("domains/detail?site=s&host=demo.test&tab=logs&minutes=1440")
        expect(self.button("查询")).to_be_enabled()
        self.assertFalse(self.writes)
        self.button("查询").click()
        expect(self.page.locator(".workspace")).to_contain_text("/ok")
        self.button("重置").click()
        expect(self.button("查询")).to_be_visible()
        query = parse_qs(urlsplit(self.page.url).fragment.split("?", 1)[1])
        for key, value in [("host", "demo.test"), ("site", "s"), ("tab", "logs")]:
            self.assertEqual(query[key], [value])
        self.assertEqual([row[1] for row in self.writes], ["logs/query"])

    def test_log_window_and_type_filters(self):
        self.open("logs?service=s&host=demo.test&preset=5xx&minutes=129600")
        expect(self.page.get_by_label("时间范围")).to_have_value("129600")
        self.button("查询").click()
        expect(self.page.locator(".workspace")).to_contain_text("/ok")
        query = self.writes[-1][2]
        self.assertEqual((query["siteId"], query["hosts"], query["preset"]), ("s", ["demo.test"], "5xx"))
        seconds = self.page.evaluate("since => (Date.now() - Date.parse(since)) / 1000", query["since"])
        self.assertAlmostEqual(seconds, 90 * 86400, delta=10)
        self.open("logs?scope=node%3An&logDuration=1000&logBlocked=1&logMethods=GET&logClasses=5")
        kind = self.page.get_by_label("日志类型")
        for value in ("error", "worker", "access"):
            kind.select_option(value)
            expect(kind).to_have_value(value)
            self.assertNotRegex(self.page.url, r"log(Duration|Blocked|Methods|Classes)=")
            with self.page.expect_request("**/api/logs/query") as pending:
                self.button("查询").click()
            query = pending.value.post_data_json
            self.assertEqual(query["kind"], value)
            self.assertFalse({"minDurationMs", "blocked", "methods", "statusClasses"} & query.keys())

    def test_traffic_range_and_history(self):
        self.node["capabilities"] = [*NODE["capabilities"], "traffic-detail"]
        self.page.route("**/api/nodes/n/logs?*", lambda r: r.fulfill(json=dict(paths=[], bytes=0, requests=0)))
        with self.page.expect_request("**/api/nodes/n/logs?*") as pending:
            self.open("nodes/detail?id=n&range=7d&view=traffic")
        params = parse_qs(urlsplit(pending.value.url).query)
        self.assertEqual(params["detail"], ["traffic"])
        days = self.page.evaluate("([start,end]) => (Date.parse(end)-Date.parse(start))/86400000",
                                  [params["since"][0], params["until"][0]])
        self.assertEqual(days, 7)
        expect(self.page.locator(".workspace")).to_contain_text("响应流量明细")
        self.page.route("**/api/nodes/n/revisions", lambda r: r.fulfill(json=[
            dict(revision=1, status="historical"), dict(revision=2, status="historical")]))
        self.open("nodes/detail?id=n&tab=history")
        expect(self.button("回退至此版")).to_have_count(2)

    def test_sparse_history_paging(self):
        reads = []
        def history(route):
            body = route.request.post_data_json
            cursor = body.get("positions", {}).get("n", {}).get("cursor", "snapshot")
            reads.append((cursor, body))
            start, count, next_cursor = {
                "snapshot": (0, 0, "one"),
                "one": (0, 2, "two"),
                "two": (2, 0, "three"),
                "three": (2, 98, "tail"),
                "tail": (100, 3, None),
            }[cursor]
            entries = [dict(time="2026-12-10T00:00:00Z", kind="access", status=502, path=f"/match-{i:03}")
                       for i in range(start, start + count)]
            route.fulfill(json=dict(entries=entries, more=bool(next_cursor), scanLimited=bool(next_cursor),
                                    starts={"n": {"cursor": cursor}}, positions={"n": {"cursor": next_cursor}}))
        self.page.route("**/api/logs/query", history)
        self.open("logs?scope=node%3An&minutes=60&preset=5xx")
        self.page.get_by_label("日志关键词").fill("match")
        self.button("查询").click()
        view = self.page.locator(".workspace")
        expect(view).to_contain_text("第 1 页 · 100 条")
        expect(view).to_contain_text("/match-099")
        self.assertEqual([r["limit"] for _, r in reads], [100, 100, 98, 98])
        self.button("下一页").first.click()
        expect(view).to_contain_text("第 2 页 · 3 条")
        expect(view).to_contain_text("/match-100")
        expect(self.button("下一页").first).to_be_disabled()
        self.button("上一页").first.click()
        expect(view).to_contain_text("/match-000")
        self.assertEqual(reads[5][1]["positions"]["n"]["cursor"], "snapshot")
        for _, request in reads:
            self.assertEqual((request["since"], request["search"], request["preset"]),
                             (reads[0][1]["since"], "match", "5xx"))
        self.button("查询").click()
        expect(self.button("下一页").first).to_be_enabled()
        self.assertNotIn("positions", reads[-4][1])

    def test_no_empty_last_page(self):
        def history(route):
            cursor = route.request.post_data_json.get("positions", {}).get("n", {}).get("cursor")
            rows = [] if cursor else [dict(kind="access", status=200, path="/last-match",
                                           time="2026-12-10T00:00:00Z")] * 100
            route.fulfill(json=dict(entries=rows, more=not cursor, positions={"n": {"cursor": "end"}}))
        self.page.route("**/api/logs/query", history)
        self.open("logs?scope=node%3An&minutes=60")
        self.button("查询").click()
        self.button("下一页").first.click()
        expect(self.page.locator(".workspace")).to_contain_text("第 1 页 · 100 条 · 每页 100 条 · 已到最后一页")
        expect(self.button("下一页").first).to_be_disabled()

    def test_monitor_selection_and_return(self):
        self.page.clock.install()
        self.open("/monitors?id=a")
        header = self.page.locator(".uptime-detail-header")
        expect(header).to_contain_text("Alpha")
        search = self.page.get_by_label("搜索名称或 URL")
        search.fill("Beta")
        expect(header).to_have_count(0)
        self.page.get_by_role("group", name="监控状态").get_by_text(re.compile("故障")).click()
        self.page.locator(".uptime-groups").get_by_text("Beta").click()
        expect(header).to_contain_text("Beta")
        self.page.get_by_text("服务 Demo ↗").click()
        self.page.locator(".back-control").click()
        expect(header).to_contain_text("Beta")
        expect(search).to_have_value("Beta")
        self.assertIn("state=down", self.page.url)
        self.monitors[1]["status"] = "up"
        self.page.clock.fast_forward(11000)
        expect(header).to_have_count(0)

    def test_nginx_upgrade_inventory_and_selected_rollout(self):
        self.node.update(name="Primary", hostname="node-" + "long-hostname-" * 5,
                         address="203.0.113.254", nginxVersion="nginx/1.26.3", capabilities=["nginx-upgrade"])
        stable = dict(id="stable", version="1.30.9", os="linux", arch="amd64", size=4096, sha256="d" * 64)
        self.nginx_releases = [dict(stable, id="mainline", version="1.31.7"), stable]
        excluded = dict(Newer=dict(nginxVersion="nginx/1.31.9"), Current=dict(nginxVersion="nginx/1.30.9"),
                        Offline=dict(status="offline"), Legacy=dict(capabilities=[]), Arm=dict(arch="arm64"),
                        Pending=dict(desiredRevision=2), Updating=dict(upgradeStatus="pending", expectedVersion="v3.0.0"),
                        Switching=dict(nginxUpgrade=dict(attempt="a", status="switching", version="1.30.9")))
        nodes = [self.node, dict(self.node, id="backup", name="Backup")]
        nodes.extend(dict(self.node, id=name, name=name, **flags) for name, flags in excluded.items())
        self.page.route("**/api/nodes?view=summary", lambda route: route.fulfill(json=nodes))

        def update(route):
            self.writes.append((route.request.method, route.request.post_data_json))
            self.node["nginxUpgrade"] = dict(attempt="b", status="downloading", version="1.30.9", releaseId="stable")
            route.fulfill(json=self.node)

        self.page.route("**/api/nodes/n/nginx-update", update)
        self.open("nodes")
        row = self.page.get_by_role("row").filter(has_text="Primary")
        address = row.locator(".machine-address")
        expect(address).to_have_text(self.node["address"])
        expect(address).to_be_in_viewport(ratio=1)
        self.assertTrue(address.evaluate("el => el.scrollWidth <= el.clientWidth"))
        expect(row).to_contain_text("1.26.3")
        self.button("一键升级 Nginx (2)").click()
        modal = self.page.locator(".arco-modal")
        expect(modal.get_by_role("checkbox")).to_have_count(2)
        expect(modal).to_contain_text(re.compile(r"1\.26\.3.*→.*1\.30\.9"))
        expect(modal).not_to_contain_text("1.31.7")
        modal.get_by_role("checkbox", name=re.compile("Backup")).uncheck()
        modal.get_by_role("checkbox", name=re.compile("Primary")).check()
        self.assertEqual(self.nginx_reads, 1)
        self.assertEqual(self.writes, [])
        self.button("确认升级 Nginx").click()
        expect(modal).to_have_count(0)
        expect(row).to_contain_text("下载中")
        expect(self.button("一键升级 Nginx (1)")).to_be_visible()
        self.assertEqual(self.writes, [("POST", {"releaseId": "stable"})])

    def test_openresty_download_and_manual_upgrade(self):
        self.node.update(nginxVersion="openresty/1.31.9.1", capabilities=["nginx-upgrade", "openresty-runtime"])

        def check(route):
            self.nginx_releases = [dict(id="or", version="openresty-1.31.10.1", os="linux",
                                        arch="amd64", size=4718611, sha256="a" * 64)]
            route.fulfill(json=dict(running=True))

        self.page.route("**/api/nginx/openresty/check", check)
        self.open("nodes?tab=releases")
        self.button("检查并下载").click()
        expect(self.page.get_by_text("正在检查并准备安装包…")).to_be_visible()
        expect(self.page.get_by_text("Nginx 1.31.10", exact=False)).to_be_visible()
        self.assertEqual(self.writes, [])
        self.button("升级 OpenResty").click()
        expect(self.page.locator(".arco-drawer")).to_contain_text("OpenResty 1.31.10.1")
        expect(self.button("确认切换 Nginx")).to_be_disabled()

    def test_nginx_upgrade_receipt_and_rollback(self):
        self.node.update(nginxVersion="nginx/1.26.3", capabilities=["nginx-upgrade"])
        package = dict(id="ngx1", version="1.30.8", os="linux", arch="amd64", size=4096, sha256="d" * 64)
        self.nginx_releases = [package, dict(package, id="other", arch="arm64", version="1.31.0")]

        def update(route):
            body = route.request.post_data_json
            self.writes.append(body)
            rollback = body.get("rollback", False)
            self.node["nginxUpgrade"] = dict(attempt=str(len(self.writes)), releaseId=body.get("releaseId"),
                                             rollback=rollback, version="nginx/1.26.3" if rollback else "1.30.8",
                                             status="pending")
            route.fulfill(json=self.node)

        self.page.route("**/api/nodes/n/nginx-update", update)
        self.open("nodes?tab=releases")
        self.button("升级 Nginx").click()
        drawer = self.page.locator(".arco-drawer")
        expect(drawer.get_by_role("radio")).to_have_count(1)
        expect(drawer).to_contain_text("新连接")
        expect(self.button("确认切换 Nginx")).to_be_disabled()
        drawer.get_by_role("radio").check()
        self.button("确认切换 Nginx").click()
        expect(drawer).to_contain_text("等待机器回报")
        expect(self.button("确认切换 Nginx")).to_have_count(0)
        expect(drawer).not_to_contain_text("已切换")
        self.node.update(nginxVersion="nginx/1.30.8", nginxReleaseId="ngx1", nginxPreviousVersion="nginx/1.26.3")
        self.node["nginxUpgrade"]["status"] = "applied"
        drawer.get_by_role("button", name="刷新").click()
        expect(drawer).to_contain_text("已切换")
        expect(drawer.get_by_role("radio", name=re.compile("1.30.8"))).to_be_disabled()
        drawer.get_by_role("radio", name=re.compile("切回上一版")).check()
        self.button("确认切回上一版").click()
        expect(drawer).to_contain_text("等待机器回报")
        self.assertEqual(self.writes, [dict(releaseId="ngx1"), dict(rollback=True)])
        self.node["nginxUpgrade"].update(status="failed", error="现有配置检查未通过")
        drawer.get_by_role("button", name="刷新").click()
        expect(drawer).to_contain_text("现有配置检查未通过")
        expect(drawer).to_contain_text("nginx/1.30.8")

    def test_nginx_upgrade_requires_capability(self):
        self.open("nodes")
        expect(self.button("一键升级接入程序 (1)")).to_be_visible()
        self.page.locator(".worker-inventory tbody .arco-checkbox").first.click()
        expect(self.button("批量升级接入程序")).to_be_enabled()
        self.page.get_by_label("更多操作").first.click()
        self.page.get_by_text("升级 Nginx", exact=True).click()
        expect(self.page.locator(".arco-drawer")).to_contain_text("请先升级这台机器的接入程序")
        expect(self.button("确认切换 Nginx")).to_have_count(0)

    def test_upgrade_then_downgrade(self):
        self.open("nodes?tab=releases")
        self.button("升级到 v3.0.0").click()
        # The accepted task must be visible even if the first refresh fails.
        self.page.route("**/api/nodes?view=summary", lambda route: route.abort(), times=1)
        self.button("确认下发").click()
        drawer = self.page.locator(".arco-drawer")
        expect(drawer).to_contain_text("等待回报")
        expect(drawer).not_to_contain_text("机器任务已变更")
        self.node.update(version="v3.0.0", upgradeStatus="applied")
        drawer.get_by_role("button", name="刷新").click()
        self.button("选择其他版本").click()
        expect(drawer.locator(".upgrade-version-pair")).to_contain_text("v3.0.0")
        expect(drawer.locator(".upgrade-choice")).to_contain_text("回退")
        drawer.locator(".upgrade-choice").click()
        expect(self.button("确认回退")).to_be_enabled()

    def test_upgrade_replaced_and_failed(self):
        self.page.clock.install()
        self.open("nodes?tab=releases")
        self.button("升级到 v3.0.0").click()
        self.button("确认下发").click()
        drawer = self.page.locator(".arco-drawer")
        expect(drawer).to_contain_text("等待回报")
        self.node.update(upgradeAttempt="new", releaseId="r2", expectedVersion="v2.0.0", upgradeStatus="failed")
        drawer.get_by_role("button", name="刷新").click()
        expect(drawer).to_contain_text("机器任务已变更")
        self.button("重试或改选版本").click()
        expect(drawer.locator(".upgrade-choice.selected")).to_contain_text("v2.0.0")
        expect(self.button("确认下发")).to_be_enabled()
        self.node.update(version="v3.0.0", upgradeStatus="applied")
        self.page.clock.fast_forward(8100)
        expect(self.button("确认回退")).to_be_enabled()
        expect(self.button("确认下发")).to_have_count(0)

    def test_mobile_navigation_and_long_header(self):
        self.page.set_viewport_size({"width": 375, "height": 812})
        self.site["domains"] = [f"long-name-{i}.demo.test" for i in range(100)]
        self.open(ROUTING + "&edit=1")
        self.page.get_by_label("服务名称").fill("Local name")
        header = self.page.locator(".sticky-detail-header")
        expect(header).to_contain_text("另有 99 个域名")
        self.page.get_by_label("更多操作").first.click()
        expect(self.page.get_by_text(re.compile("克隆服务"))).to_have_class(re.compile("disabled"))
        self.page.keyboard.press("Escape")
        expect(self.page.get_by_label("服务名称")).to_have_value("Local name")
        self.page.locator(".workspace").evaluate("el => el.scrollTop = 850")
        self.assertLess(header.bounding_box()["height"], 330)
        self.page.set_viewport_size({"width": 812, "height": 375})
        expect(header).to_have_css("position", "static")
        self.page.set_viewport_size({"width": 375, "height": 812})
        opener = self.button("展开导航")
        opener.click()
        expect(self.page.locator(".sidebar a:focus")).to_have_count(1)
        self.page.keyboard.press("Escape")
        expect(opener).to_be_focused()
        for _ in range(3):
            self.page.keyboard.press("Tab")
            expect(self.page.locator(".sidebar :focus")).to_have_count(0)

    def test_http01_candidates_and_dns_notice(self):
        def preview(route):
            self.writes.append(route.request.post_data_json)
            route.fulfill(json={"demo.test": ["Primary", "Secondary"]})

        self.page.route("**/api/certificates/http01-ingress", preview)
        self.open("certificates")
        self.button("申请或导入证书").click()
        self.page.get_by_placeholder("example.com 或公网 IP").fill("demo.test")
        expect(self.page.get_by_text("demo.test → Primary、Secondary")).to_be_visible()
        expect(self.page.get_by_text(re.compile("请核对公网 DNS"))).to_be_visible()
        self.assertEqual(self.writes, [{"domains": ["demo.test"]}])

    def test_monitor_target_change_warning(self):
        self.open("monitors?id=a")
        self.button("编辑").click()
        notice = self.page.get_by_text(re.compile("探测目标已改变"))
        self.page.get_by_label("监控名称").fill("New name")
        expect(notice).to_have_count(0)
        target = self.page.get_by_label("目标 URL")
        target.fill("https://second.test")
        expect(notice).to_be_visible()
        target.fill("http://demo.test")
        expect(notice).to_have_count(0)
        self.assertEqual(self.writes, [])

    def test_monitor_target_change_refreshes_history(self):
        self.page.clock.install()
        self.monitors[0] = dict(MONITOR, lastCheckedAt=1723000000)

        def history(route):
            latency = 111 if self.monitors[0]["url"] == MONITOR["url"] else 222
            route.fulfill(json=dict(incidents=[], buckets=[], recent=[], avgLatency=latency))

        self.page.route("**/api/uptime/monitors/a/history", history)
        self.open("monitors?id=a")
        header = self.page.locator(".uptime-detail")
        expect(header).to_contain_text("111")
        self.monitors[0].update(url="https://second.test")
        self.page.clock.fast_forward(11000)
        expect(header).to_contain_text("second.test")
        expect(header).to_contain_text("222")
        expect(header).not_to_contain_text("111")


if __name__ == "__main__":
    unittest.main(verbosity=2)
