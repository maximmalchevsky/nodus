"""Refresh the DMG Finder layout with ds_store==1.3.4 and mac_alias==2.2.4.

The release build copies this fixed template without installing Python packages
or controlling Finder on the build machine.
"""
from pathlib import Path
from ds_store import DSStore

template = Path(__file__).resolve().parents[1] / "FinderLayout.bin"
positions = {"Nodus.app": (140, 120), "Applications": (400, 120)}

with DSStore.open(str(template), "w+") as store:
    root = store["."]
    root["vSrn"] = ("long", 1)
    root["icvl"] = ("type", b"icnv")
    root["bwsp"] = {
        "WindowBounds": "{{260, 180}, {540, 280}}",
        "ShowToolbar": False,
        "ShowStatusBar": False,
        "ShowPathbar": False,
        "ShowSidebar": False,
        "ContainerShowSidebar": False,
        "ShowTabView": False,
        "PreviewPaneVisibility": False,
    }
    root["icvp"] = {
        "viewOptionsVersion": 1,
        "iconSize": 128.0,
        "textSize": 14.0,
        "arrangeBy": "none",
        "labelOnBottom": True,
        "backgroundType": 0,
        "showIconPreview": True,
        "showItemInfo": False,
        "gridSpacing": 100.0,
        "gridOffsetX": 0.0,
        "gridOffsetY": 0.0,
    }
    for name, point in positions.items():
        store[name]["Iloc"] = point
