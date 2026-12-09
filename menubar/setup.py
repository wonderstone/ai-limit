"""py2app 构建脚本

构建命令：

    cd menubar && python3 setup.py py2app

为什么不能用 Anaconda Python：Anaconda Python 的 C 扩展（_sqlite3 / _ssl / lz4 等）依赖 Anaconda
私有 dylib（libsqlite3.0、libssl.3、liblz4.1 等），py2app 默认不打包这些
dylib，导致 bundle 运行时找不到符号。homebrew / python.org / pyenv 的 Python 用
系统级 libsqlite3、libssl 等，可以直接打包成可分发的 .app。
"""
import sys
import pathlib

# 让 py2app 看到项目根的 usage.py
sys.path.insert(0, str(pathlib.Path(__file__).parent.parent))

from setuptools import setup
from ai_limit.version import __build_version__, __version__

APP = ["ai-limit-app.py"]
OPTIONS = {
    "argv_emulation": False,
    "resources": [str(pathlib.Path(__file__).resolve().parents[1] / "browser" / "page-refresh")],
    "iconfile": "ai-limit.icns",
    "packages": [
        "rumps",
        "browser_cookie3",
        "Cryptodome",
        "requests",
        # certifi must stay an on-disk package: from inside python311.zip its
        # cacert.pem is extracted to a temp file that macOS eventually deletes
        # under a long-running app, breaking every TLS call.
        "certifi",
        "charset_normalizer",
        "alibabacloud_bssopenapi20171214",
        "alibabacloud_tea_openapi",
    ],
    "includes": ["usage", "ai_limit.llm_api", "ai_limit.llm_balance", "ai_limit.cookie_export"],
    "plist": {
        "LSUIElement": True,                          # 不在 Dock 显示
        "CFBundleName": "ai-limit",
        "CFBundleDisplayName": "ai-limit",
        "CFBundleIdentifier": "com.zhuchenxi.ai-limit",
        "CFBundleVersion": __build_version__,
        "CFBundleShortVersionString": __version__,
        "NSHumanReadableCopyright": "© 2026 zhuchenxi",
        "LSEnvironment": {
            "LANG": "en_US.UTF-8",
            "LC_ALL": "en_US.UTF-8",
            "PYTHONUTF8": "1",
            "AI_LIMIT_LLM_ENV_FILES": "/Users/wonderstone/.config/ai-limit/llm.env",
        },
    },
}

setup(
    name="ai-limit",
    app=APP,
    options={"py2app": OPTIONS},
    setup_requires=["py2app"],
)
