#!/usr/bin/env python3
"""Build the browser assets from canonical sources and update template references.

Generated assets embed their content digest so a changed stylesheet or script
gets a new URL. Canonical sources stay in web/static; old hashed copies are
removed so obsolete prototypes cannot be shipped by the go:embed pattern.
"""
import hashlib
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
STATIC = ROOT / "web" / "static"
TEMPLATES = ROOT / "web" / "templates"
GENERATED = re.compile(r"^(?:app|signin|setup|theme)\.[0-9a-f]{10}\.(?:js|css)$")

def read(name: str) -> str:
    return (STATIC / name).read_text(encoding="utf-8").replace("\r\n", "\n")

def write_hashed(prefix: str, suffix: str, text: str) -> str:
    digest = hashlib.sha256(text.encode("utf-8")).hexdigest()[:10]
    name = f"{prefix}.{digest}.{suffix}"
    (STATIC / name).write_text(text, encoding="utf-8", newline="\n")
    return name

def main() -> None:
    css = (
        read("app.css").rstrip("\n")
        + "\n\n/* 通知接入：分步配置界面 */\n" + read("integrations.css").strip("\n")
        + "\n\n/* 统一设计系统：令牌、控件、布局与响应式 */\n" + read("design_system.css").strip("\n")
        + "\n"
    )
    js = "\n".join([read("integrations.core.js").rstrip("\n"), "; " + read("integrations.js").rstrip("\n"), "; " + read("onboarding.core.js").rstrip("\n"), "; " + read("auto_reply.js").rstrip("\n"), "; " + read("app.js").rstrip("\n")]) + "\n"
    app_css = write_hashed("app", "css", css)
    app_js = write_hashed("app", "js", js)
    theme_js = write_hashed("theme", "js", read("theme.js").rstrip("\n") + "\n")
    signin_js = write_hashed("signin", "js", read("signin.js").rstrip("\n") + "\n")
    setup_js = write_hashed("setup", "js", read("setup.js").rstrip("\n") + "\n")
    for source in list(STATIC.iterdir()):
        if source.is_file() and GENERATED.match(source.name) and source.name not in {app_css, app_js, theme_js, signin_js, setup_js}:
            source.unlink()
    for name in ("app.html", "signin.html", "setup.html"):
        path = TEMPLATES / name
        html = path.read_text(encoding="utf-8")
        html, n1 = re.subn(r"/assets/app(?:\.[a-z0-9]+)?\.css", f"/assets/{app_css}", html)
        html, n2 = re.subn(r"/assets/app(?:\.[a-z0-9]+)?\.js", f"/assets/{app_js}", html)
        html, n3 = re.subn(r"/assets/signin(?:\.[a-z0-9]+)?\.js", f"/assets/{signin_js}", html)
        html, n4 = re.subn(r"/assets/setup(?:\.[a-z0-9]+)?\.js", f"/assets/{setup_js}", html)
        html, n5 = re.subn(r"/assets/theme(?:\.[a-z0-9]+)?\.js", f"/assets/{theme_js}", html)
        if n1 != 1:
            raise SystemExit(f"{name}: expected one app stylesheet reference, got {n1}")
        expected_scripts = 1 if name == "app.html" else 0
        if n2 != expected_scripts or n3 != (1 if name == "signin.html" else 0) or n4 != (1 if name == "setup.html" else 0) or n5 != 1:
            raise SystemExit(f"{name}: unexpected script references {n2}/{n3}/{n4}/{n5}")
        path.write_text(html, encoding="utf-8", newline="\n")
    print(f"css  {app_css}  {len(css.encode())} bytes")
    print(f"app  {app_js}  {len(js.encode())} bytes")
    print(f"theme {theme_js}  {len((read('theme.js')).encode())} bytes")
    print(f"auth {signin_js} / {setup_js}")

if __name__ == "__main__":
    main()
