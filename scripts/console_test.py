"""Exercise the built console in Chromium with local, deterministic API responses."""

import pathlib
import re
import unittest
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

DIST = pathlib.Path(__file__).resolve().parents[1] / "web" / "dist"
ORIGIN = "https://console.invalid/"
ROUTING = "services/detail?id=s&tab=routing"
SITE = dict(id="s", name="Demo", draftVersion="first", enabled=True, httpPort=80, httpsPort=0,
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
        self.tokens = {"n": "review-A"}
        self.monitors = [MONITOR, dict(MONITOR, id="b", name="Beta", status="down")]
        self.migration = dict(id="m", sourceId="n", targetId="other", siteIds=["s"], status="committed",
                              domainRules=[dict(id="r", siteId="s", domain="demo.test", cidr="192.0.2.0/24", matched=False)])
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
            if request.method in ("PUT", "PATCH"):
                incoming = request.post_data_json
                if incoming.get("draftVersion") != self.site["draftVersion"]:
                    return route.fulfill(status=409, json={"error": "服务草稿已变化或缺少版本，请核对最新配置后再保存"})
                self.site.update(incoming)
                self.site["draftVersion"] += "-next"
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
        elif path == "nodes":
            data = [self.node]
        elif path == "migrations":
            data = [self.migration]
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
        elif path == "publish/status":
            if params.get("view") == ["summary"]:
                data = dict(failed=0, syncing=1, offline=0)
            else:
                data = [dict(nodeId=node, nodeName="Node " + node, nodeStatus="online",
                             action="publish", desiredRevision=1, appliedRevision=1, token=token,
                             syncBytes=2048, syncLimitBytes=16777216, largestService="Demo", largestServiceBytes=1024,
                             changes=[dict(siteId="s", name="Demo", kind="updated",
                                           details=["路由或上游"], fingerprint=token)])
                        for node, token in self.tokens.items()]
        elif path == "publish":
            if request.post_data_json["review"] != self.tokens:
                return route.fulfill(status=409, json={"error": "机器配置发布状态已变化，请刷新后确认"})
            data = {"revisions": {node: 2 for node in self.tokens}}
        elif path == "uptime/monitors":
            data = self.monitors
        elif path.endswith("/history"):
            data = dict(incidents=[], buckets=[], recent=[])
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

    def test_stale_form_keeps_input(self):
        self.open(ROUTING + "&edit=1")
        name = self.page.get_by_label("服务名称")
        name.fill("Local rename")
        self.site.update(draftVersion="newer", domains=["demo.test", "added.test"])
        self.button("保存").click()
        expect(self.page.get_by_text(re.compile("服务草稿已变化"))).to_be_visible()
        expect(name).to_have_value("Local rename")
        self.assertEqual(self.writes, [("PATCH", "services/s", {"draftVersion": "first", "name": "Local rename"})])
        self.page.get_by_label("绑定域名").fill("demo.test\nlocal.test")
        self.button("保存草稿").click()
        expect(self.page.get_by_text(re.compile("服务草稿已变化"))).to_be_visible()
        self.assertEqual(self.writes[-1][0], "PUT")
        self.assertEqual(self.writes[-1][2]["draftVersion"], "first")
        self.assertIn("added.test", self.site["domains"])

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
        self.assertEqual([row[0] for row in self.writes], ["PATCH", "PUT", "PUT"])
        self.assertEqual(self.site["name"], "Renamed")
        self.assertIn("review.test", self.site["domains"])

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

    def test_publish_review_freezes_batch(self):
        self.tokens["b"] = "review-B"
        self.page.clock.install()
        self.open("nodes?tab=publish")
        self.button("发布全部变更（2）").click()
        modal = self.page.locator(".arco-modal")
        confirm = modal.get_by_role("button", name="确认发布")
        expect(confirm).to_be_enabled()
        expect(modal).to_contain_text("最大服务 Demo")
        self.tokens["b"] = "changed"
        self.page.clock.fast_forward(16000)
        expect(confirm).to_be_disabled()
        expect(modal.get_by_role("alert")).to_contain_text("Node b · Demo（路由或上游）")
        self.assertFalse(self.writes)
        self.button("重新核对").click()
        confirm.click()
        expect(modal).to_have_count(0)
        self.assertEqual(self.writes, [("POST", "publish", {"nodeIds": ["n", "b"], "review": self.tokens})])

    def test_publish_rejected_before_next_poll(self):
        self.open("nodes?tab=publish")
        expect(self.button("确认发布")).to_be_enabled()
        self.tokens["n"] = "new"
        self.button("确认发布").click()
        modal = self.page.locator(".arco-modal")
        confirm = modal.get_by_role("button", name="确认发布")
        expect(confirm).to_be_enabled()
        confirm.click()
        expect(modal).to_contain_text("机器配置发布状态已变化")
        expect(confirm).to_be_disabled()
        self.assertEqual(self.writes[0][2]["review"], {"n": "review-A"})
        self.button("重新核对").click()
        expect(modal).not_to_contain_text("机器配置发布状态已变化")
        confirm.click()
        expect(modal).to_have_count(0)
        self.assertEqual(self.writes[-1][2]["review"], {"n": "new"})

    def test_machine_confirmation_shares_poll(self):
        self.page.clock.install()
        reads = []
        self.page.on("request", lambda r: reads.append(r.url) if "/api/publish/status?nodeId=n" in r.url else None)
        self.open("nodes/detail?id=n&tab=publish")
        self.button("确认发布").click()
        confirm = self.page.locator(".arco-modal").get_by_role("button", name="确认发布")
        expect(confirm).to_be_enabled()
        self.assertEqual(len(reads), 1)
        self.tokens["n"] = "changed"
        self.page.clock.fast_forward(5100)
        expect(confirm).to_be_disabled()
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

    def test_traffic_range_and_history_guard(self):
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
            dict(revision=1, status="historical", certificateError="证书不在有效期内",
                 certificateExpiresAt="2020-01-01T00:00:00Z"),
            dict(revision=2, status="historical", certificateExpiresAt="2099-01-01T00:00:00Z")]))
        self.open("nodes/detail?id=n&tab=history")
        expect(self.page.locator(".workspace")).to_contain_text("证书不在有效期内")
        expect(self.button("回退至此版")).to_have_count(1)

    def test_history_snapshot_pin(self):
        requests = []
        def history(route):
            body = route.request.post_data_json
            requests.append(body)
            older = body.get("positions", {}).get("n", {}).get("cursor") == "older"
            data = dict(entries=[dict(time="2026-12-10T00:00:00Z", kind="access", status=200,
                                      path="/older" if older else "/recent")], more=not older,
                        starts={"n": {"cursor": "older" if older else "snapshot"}},
                        positions={"n": {"cursor": "older"}})
            route.fulfill(json=data)
        self.page.route("**/api/logs/query", history)
        self.open("logs?scope=node%3An&minutes=60")
        self.button("查询").click()
        self.button("下一页").first.click()
        expect(self.page.locator(".workspace")).to_contain_text("/older")
        self.button("第一页").first.click()
        expect(self.page.locator(".workspace")).to_contain_text("/recent")
        self.assertEqual(requests[-1]["positions"]["n"]["cursor"], "snapshot")
        self.assertEqual(requests[0]["since"], requests[-1]["since"])
        self.button("查询").click()
        expect(self.button("下一页").first).to_be_enabled()
        self.assertNotIn("positions", requests[-1])

    def test_migration_receipts(self):
        self.page.clock.install()
        self.open("nodes?tab=migrations&migration=m")
        drawer = self.page.locator(".arco-drawer")
        expect(drawer).to_contain_text("192.0.2.0/24")
        expect(self.button("从旧节点移除已迁服务")).to_be_disabled()
        expect(self.button("重新验证目标")).to_be_enabled()
        self.migration["domainRules"][0]["matched"] = True
        self.page.clock.fast_forward(8500)
        expect(self.button("从旧节点移除已迁服务")).to_be_enabled()
        self.migration.update(status="retired", retirementRevision=7)
        self.page.clock.fast_forward(8500)
        expect(drawer).to_contain_text("已请求撤源，等待来源确认")
        self.migration.update(sourceConfirmed=True)
        self.page.clock.fast_forward(8500)
        expect(drawer).to_contain_text("来源已确认撤源")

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

    def test_member_access_confirmation(self):
        users = [dict(id="owner", name="Operator", current=True), dict(id="member", name="Colleague", disabled=False)]
        self.page.route("**/api/console-access", lambda route: route.fulfill(json=dict(allowlist=[], clientIp="127.0.0.1")))
        self.page.route("**/api/account/invitations", lambda route: route.fulfill(
            json=dict(enabled=True, invitations=[], members=users)))

        def set_access(route):
            self.writes.append((route.request.method, route.request.post_data_json))
            users[1]["disabled"] = route.request.post_data_json["disabled"]
            route.fulfill(json={"ok": True})

        self.page.route("**/api/account/members/member", set_access)
        self.open("alerts?tab=settings&section=security")
        expect(self.button("停用")).to_have_count(1)
        self.button("停用").click()
        expect(self.page.get_by_text(re.compile("成员「Colleague」"))).to_be_visible()
        self.assertEqual(self.writes, [])
        self.button("确认停用").click()
        self.button("启用").click()
        self.button("确认启用").click()
        expect(self.button("停用")).to_have_count(1)
        self.assertEqual(self.writes, [("PUT", dict(disabled=True, confirm=True)), ("PUT", dict(disabled=False, confirm=True))])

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
