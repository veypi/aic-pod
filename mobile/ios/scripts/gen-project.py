#!/usr/bin/env python3
"""生成 IvecAI.xcodeproj：iOS App + 单 target watchOS App。

mbp 上不依赖 xcodegen / tuist；源码增删后重复执行即可。
"""

import argparse
import hashlib
import sys
from pathlib import Path

FILE_TYPES = {
    ".swift": "sourcecode.swift",
    ".xcassets": "folder.assetcatalog",
    ".xcprivacy": "text.plist.privacy",
    ".plist": "text.plist.xml",
    ".entitlements": "text.plist.entitlements",
    ".md": "net.daringfireball.markdown",
    ".json": "text.json",
    ".html": "text.html",
    ".js": "sourcecode.javascript",
    ".wasm": "application/octet-stream",
    ".png": "image.png",
    ".ttf": "font.ttf",
    ".sh": "text.script.sh",
    ".py": "text.script.python",
}
RESOURCE_NAMES = {"Assets.xcassets", "PrivacyInfo.xcprivacy"}
RESOURCE_EXTS = {".ttf", ".otf", ".html", ".js", ".wasm"}
EXTERNAL_RESOURCES = [("l10n.json", "../../client-bridge/l10n.json")]


def uid(*parts: str) -> str:
    digest = hashlib.sha1("::".join(parts).encode("utf-8")).hexdigest().upper()
    return digest[:24]


class Project:
    def __init__(self, root: Path, project_name: str, bundle_id: str, team_id: str,
                 deployment_target: str, marketing_version: str, build_version: str):
        self.root = root
        self.project_name = project_name
        self.watch_name = "IvecWatch"
        self.bundle_id = bundle_id
        self.team_id = team_id
        self.deployment_target = deployment_target
        self.marketing_version = marketing_version
        self.build_version = build_version
        self.objects: list[str] = []
        self.file_refs: dict[str, str] = {}

    def collect(self, directory: str) -> tuple[list[Path], list[Path]]:
        sources, resources = [], []
        for path in sorted((self.root / directory).rglob("*")):
            if path.name.startswith("."):
                continue
            if path.is_dir():
                if path.suffix == ".xcassets":
                    resources.append(path)
                continue
            if path.suffix == ".swift":
                sources.append(path)
            elif path.name in RESOURCE_NAMES or path.suffix in RESOURCE_EXTS:
                resources.append(path)
        return sources, resources

    def file_ref(self, path: Path) -> str:
        rel = path.relative_to(self.root)
        key = str(rel)
        if key in self.file_refs:
            return self.file_refs[key]
        ref = uid("fileref", key)
        self.file_refs[key] = ref
        kind = FILE_TYPES.get(path.suffix, "text")
        self.objects.append(
            f'\t\t{ref} /* {path.name} */ = {{isa = PBXFileReference; '
            f'lastKnownFileType = {kind}; path = "{path.name}"; sourceTree = "<group>"; }};'
        )
        return ref

    def build_file(self, ref: str, name: str, target: str, phase: str) -> str:
        build = uid("buildfile", target, phase, ref)
        self.objects.append(
            f'\t\t{build} /* {name} in {phase} */ = {{isa = PBXBuildFile; '
            f'fileRef = {ref} /* {name} */; }};'
        )
        return build

    def path_build(self, path: Path, target: str, phase: str) -> str:
        return self.build_file(self.file_ref(path), path.name, target, phase)

    def group_tree(self, products: list[str]) -> str:
        groups: dict[str, str] = {}

        def group_for(rel_dir: Path) -> str:
            key = str(rel_dir)
            if key in groups:
                return groups[key]
            gid = uid("group", key)
            groups[key] = gid
            children: list[str] = []
            for child in sorted((self.root / rel_dir).iterdir()):
                if child.name.startswith("."):
                    continue
                if child.is_dir():
                    if child.suffix == ".xcassets":
                        children.append(self.file_ref(child))
                    else:
                        children.append(group_for(child.relative_to(self.root)))
                elif child.is_file():
                    children.append(self.file_ref(child))
            self.objects.append(
                f'\t\t{gid} /* {rel_dir.name} */ = {{isa = PBXGroup; '
                f'children = ({", ".join(children)}); path = "{rel_dir.name}"; sourceTree = "<group>"; }};'
            )
            return gid

        app_group = group_for(Path("IvecAI"))
        watch_group = group_for(Path("IvecWatch"))
        shared_group = group_for(Path("Shared"))
        products_group = uid("group", "Products")
        self.objects.append(
            f'\t\t{products_group} /* Products */ = {{isa = PBXGroup; '
            f'children = ({", ".join(products)}); name = Products; sourceTree = "<group>"; }};'
        )
        main_group = uid("group", "main")
        self.objects.append(
            f'\t\t{main_group} = {{isa = PBXGroup; '
            f'children = ({app_group}, {watch_group}, {shared_group}, {products_group}); sourceTree = "<group>"; }};'
        )
        return main_group

    def phase(self, kind: str, name: str, target: str, files: list[str],
              dst_path: str = "") -> str:
        phase_id = uid("phase", target, name)
        extra = ""
        if kind == "PBXCopyFilesBuildPhase":
            extra = f'dstPath = "{dst_path}"; dstSubfolderSpec = 16; name = "{name}"; '
        self.objects.append(
            f'\t\t{phase_id} /* {name} */ = {{isa = {kind}; {extra}'
            f'buildActionMask = 2147483647; files = ({", ".join(files)}); '
            f'runOnlyForDeploymentPostprocessing = 0; }};'
        )
        return phase_id

    def external_resources(self, target: str) -> list[str]:
        builds = []
        for name, relative in EXTERNAL_RESOURCES:
            ref = uid("fileref", "external", name)
            key = "external/" + name
            if key not in self.file_refs:
                self.file_refs[key] = ref
                self.objects.append(
                    f'\t\t{ref} /* {name} */ = {{isa = PBXFileReference; '
                    f'lastKnownFileType = text.json; name = "{name}"; path = "{relative}"; '
                    f'sourceTree = SOURCE_ROOT; }};'
                )
            builds.append(self.build_file(ref, name, target, "Resources"))
        return builds

    def product(self, name: str) -> str:
        ref = uid("product", name)
        self.objects.append(
            f'\t\t{ref} /* {name}.app */ = {{isa = PBXFileReference; '
            f'explicitFileType = wrapper.application; includeInIndex = 0; '
            f'path = {name}.app; sourceTree = BUILT_PRODUCTS_DIR; }};'
        )
        return ref

    def target(self, name: str, product_ref: str, product_type: str,
               phases: list[str], dependencies: list[str], config_list: str) -> str:
        target_id = uid("target", name)
        self.objects.append(
            f'\t\t{target_id} /* {name} */ = {{\n'
            f'\t\t\tisa = PBXNativeTarget;\n'
            f'\t\t\tbuildConfigurationList = {config_list} /* Build configuration list for PBXNativeTarget "{name}" */;\n'
            f'\t\t\tbuildPhases = ({", ".join(phases)});\n'
            f'\t\t\tbuildRules = ();\n'
            f'\t\t\tdependencies = ({", ".join(dependencies)});\n'
            f'\t\t\tname = {name};\n'
            f'\t\t\tproductName = {name};\n'
            f'\t\t\tproductReference = {product_ref} /* {name}.app */;\n'
            f'\t\t\tproductType = "{product_type}";\n'
            '\t\t};'
        )
        return target_id

    def dependency(self, project_id: str, watch_target: str) -> str:
        proxy = uid("proxy", "watch")
        dependency = uid("dependency", "watch")
        self.objects.append(
            f'\t\t{proxy} = {{isa = PBXContainerItemProxy; containerPortal = {project_id}; '
            f'proxyType = 1; remoteGlobalIDString = {watch_target}; remoteInfo = {self.watch_name}; }};'
        )
        self.objects.append(
            f'\t\t{dependency} = {{isa = PBXTargetDependency; target = {watch_target}; '
            f'targetProxy = {proxy}; }};'
        )
        return dependency

    def configurations(self, scope: str, name: str,
                       debug: list[tuple[str, str]], release: list[tuple[str, str]]) -> str:
        ids = []
        for configuration, settings in (("Debug", debug), ("Release", release)):
            cid = uid("config", scope, name, configuration)
            ids.append(cid)
            body = "\n".join(f'\t\t\t\t{k} = {v};' for k, v in settings)
            self.objects.append(
                f'\t\t{cid} /* {configuration} */ = {{isa = XCBuildConfiguration; '
                f'buildSettings = {{\n{body}\n\t\t\t}}; name = {configuration}; }};'
            )
        list_id = uid("configlist", scope, name)
        self.objects.append(
            f'\t\t{list_id} /* Build configuration list for {scope} "{name}" */ = {{'
            f'isa = XCConfigurationList; buildConfigurations = ({ids[0]}, {ids[1]}); '
            f'defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};'
        )
        return list_id

    def generate(self) -> str:
        app_sources, app_resources = self.collect("IvecAI")
        watch_sources, watch_resources = self.collect("IvecWatch")
        shared = self.root / "Shared" / "WatchContract.swift"
        app_sources.append(shared)
        watch_sources.append(shared)
        # 复用同一份商店图标与隐私清单，不维护第二份二进制资源。
        watch_resources += [
            self.root / "IvecAI" / "Resources" / "Assets.xcassets",
            self.root / "IvecAI" / "Resources" / "PrivacyInfo.xcprivacy",
        ]

        app_product = self.product(self.project_name)
        watch_product = self.product(self.watch_name)
        main_group = self.group_tree([app_product, watch_product])

        app_phases = [
            self.phase("PBXSourcesBuildPhase", "Sources", self.project_name,
                       [self.path_build(p, self.project_name, "Sources") for p in app_sources]),
            self.phase("PBXFrameworksBuildPhase", "Frameworks", self.project_name, []),
            self.phase("PBXResourcesBuildPhase", "Resources", self.project_name,
                       [self.path_build(p, self.project_name, "Resources") for p in app_resources]
                       + self.external_resources(self.project_name)),
        ]
        watch_phases = [
            self.phase("PBXSourcesBuildPhase", "Sources", self.watch_name,
                       [self.path_build(p, self.watch_name, "Sources") for p in watch_sources]),
            self.phase("PBXFrameworksBuildPhase", "Frameworks", self.watch_name, []),
            self.phase("PBXResourcesBuildPhase", "Resources", self.watch_name,
                       [self.path_build(p, self.watch_name, "Resources") for p in watch_resources]
                       + self.external_resources(self.watch_name)),
        ]

        project_common = [
            ("ALWAYS_SEARCH_USER_PATHS", "NO"),
            ("CLANG_ANALYZER_NONNULL", "YES"),
            ("CLANG_ENABLE_MODULES", "YES"),
            ("CLANG_ENABLE_OBJC_ARC", "YES"),
            ("COPY_PHASE_STRIP", "NO"),
            ("ENABLE_STRICT_OBJC_MSGSEND", "YES"),
            ("ENABLE_USER_SCRIPT_SANDBOXING", "YES"),
            ("GCC_C_LANGUAGE_STANDARD", "gnu17"),
            ("IPHONEOS_DEPLOYMENT_TARGET", self.deployment_target),
            ("SDKROOT", "iphoneos"),
            ("SWIFT_VERSION", "5.0"),
        ]
        project_debug = project_common + [
            ("DEBUG_INFORMATION_FORMAT", "dwarf"),
            ("ENABLE_TESTABILITY", "YES"),
            ("GCC_OPTIMIZATION_LEVEL", "0"),
            ("GCC_PREPROCESSOR_DEFINITIONS", '("DEBUG=1", "$(inherited)")'),
            ("MTL_ENABLE_DEBUG_INFO", "INCLUDE_SOURCE"),
            ("ONLY_ACTIVE_ARCH", "YES"),
            ("SWIFT_ACTIVE_COMPILATION_CONDITIONS", '"DEBUG $(inherited)"'),
            ("SWIFT_OPTIMIZATION_LEVEL", '"-Onone"'),
        ]
        project_release = project_common + [
            ("DEBUG_INFORMATION_FORMAT", '"dwarf-with-dsym"'),
            ("ENABLE_NS_ASSERTIONS", "NO"),
            ("MTL_ENABLE_DEBUG_INFO", "NO"),
            ("SWIFT_COMPILATION_MODE", "wholemodule"),
            ("SWIFT_OPTIMIZATION_LEVEL", '"-O"'),
            ("VALIDATE_PRODUCT", "YES"),
        ]
        project_config = self.configurations("PBXProject", self.project_name, project_debug, project_release)

        app_common = [
            ("ASSETCATALOG_COMPILER_APPICON_NAME", "AppIcon"),
            ("CODE_SIGN_STYLE", "Automatic"),
            ("CODE_SIGN_ENTITLEMENTS", "IvecAI/IvecAI.entitlements"),
            ("CURRENT_PROJECT_VERSION", self.build_version),
            ("DEVELOPMENT_TEAM", self.team_id),
            ("ENABLE_PREVIEWS", "YES"),
            ("GENERATE_INFOPLIST_FILE", "NO"),
            ("INFOPLIST_FILE", "IvecAI/Resources/Info.plist"),
            ("LD_RUNPATH_SEARCH_PATHS", '("$(inherited)", "@executable_path/Frameworks")'),
            ("MARKETING_VERSION", self.marketing_version),
            ("PRODUCT_BUNDLE_IDENTIFIER", self.bundle_id),
            ("PRODUCT_NAME", '"$(TARGET_NAME)"'),
            ("SUPPORTED_PLATFORMS", '"iphoneos iphonesimulator"'),
            ("SWIFT_EMIT_LOC_STRINGS", "YES"),
            ("TARGETED_DEVICE_FAMILY", '"1,2"'),
        ]
        app_debug = app_common + [
            ("CODE_SIGNING_ALLOWED", "YES"),
            ("CODE_SIGNING_REQUIRED", "NO"),
            ("CODE_SIGN_IDENTITY", '"-"'),
        ]
        app_config = self.configurations("PBXNativeTarget", self.project_name, app_debug, app_common)

        watch_common = [
            ("ASSETCATALOG_COMPILER_APPICON_NAME", "AppIcon"),
            ("CODE_SIGN_STYLE", "Automatic"),
            ("CURRENT_PROJECT_VERSION", self.build_version),
            ("DEVELOPMENT_TEAM", self.team_id),
            ("ENABLE_PREVIEWS", "YES"),
            ("GENERATE_INFOPLIST_FILE", "NO"),
            ("INFOPLIST_FILE", "IvecWatch/Resources/Info.plist"),
            ("LD_RUNPATH_SEARCH_PATHS", '("$(inherited)", "@executable_path/Frameworks")'),
            ("MARKETING_VERSION", self.marketing_version),
            ("PRODUCT_BUNDLE_IDENTIFIER", self.bundle_id + ".watch"),
            ("PRODUCT_NAME", '"$(TARGET_NAME)"'),
            ("SDKROOT", "watchos"),
            ("SKIP_INSTALL", "NO"),
            ("SUPPORTED_PLATFORMS", '"watchos watchsimulator"'),
            ("SWIFT_EMIT_LOC_STRINGS", "YES"),
            ("TARGETED_DEVICE_FAMILY", "4"),
            ("WATCH_COMPANION_BUNDLE_IDENTIFIER", self.bundle_id),
            ("WATCHOS_DEPLOYMENT_TARGET", "10.0"),
        ]
        watch_debug = watch_common + [
            ("CODE_SIGNING_ALLOWED", "YES"),
            ("CODE_SIGNING_REQUIRED", "NO"),
            ("CODE_SIGN_IDENTITY", '"-"'),
        ]
        watch_config = self.configurations("PBXNativeTarget", self.watch_name, watch_debug, watch_common)

        watch_target = self.target(
            # watchOS 9+ 单 target 用普通 application；watchapp2 会触发旧式
            # CopyAndPreserveArchs，与链接产物冲突。
            self.watch_name, watch_product, "com.apple.product-type.application",
            watch_phases, [], watch_config,
        )
        project_id = uid("project", self.project_name)
        dependency = self.dependency(project_id, watch_target)
        embed_build = self.build_file(watch_product, self.watch_name + ".app", self.project_name, "Embed Watch Content")
        # Watch 应用必须嵌到 IvecAI.app/Watch/ 下（dstPath 留空会拷到 .app 根目录，
        # 配对后系统找不到 Watch 应用）；phase 也要带 name，Xcode 按名字识别嵌入阶段。
        app_phases.append(self.phase("PBXCopyFilesBuildPhase", "Embed Watch Content",
                                     self.project_name, [embed_build],
                                     dst_path="$(CONTENTS_FOLDER_PATH)/Watch"))
        app_target = self.target(
            self.project_name, app_product, "com.apple.product-type.application",
            app_phases, [dependency], app_config,
        )

        self.objects.append(
            f'\t\t{project_id} /* Project object */ = {{\n'
            f'\t\t\tisa = PBXProject;\n'
            f'\t\t\tattributes = {{\n'
            f'\t\t\t\tBuildIndependentTargetsInParallel = 1;\n'
            f'\t\t\t\tLastSwiftUpdateCheck = 1600;\n'
            f'\t\t\t\tLastUpgradeCheck = 1600;\n'
            f'\t\t\t\tTargetAttributes = {{\n'
            f'\t\t\t\t\t{app_target} = {{CreatedOnToolsVersion = 16.0;}};\n'
            f'\t\t\t\t\t{watch_target} = {{CreatedOnToolsVersion = 16.0;}};\n'
            f'\t\t\t\t}};\n'
            f'\t\t\t}};\n'
            f'\t\t\tbuildConfigurationList = {project_config};\n'
            f'\t\t\tcompatibilityVersion = "Xcode 15.0";\n'
            f'\t\t\tdevelopmentRegion = en;\n'
            f'\t\t\thasScannedForEncodings = 0;\n'
            f'\t\t\tknownRegions = (en, Base, zh_CN);\n'
            f'\t\t\tmainGroup = {main_group};\n'
            f'\t\t\tproductRefGroup = {main_group};\n'
            f'\t\t\tprojectDirPath = "";\n'
            f'\t\t\tprojectRoot = "";\n'
            f'\t\t\ttargets = ({app_target}, {watch_target});\n'
            '\t\t};'
        )
        return (
            "// !$*UTF8*$!\n{\n\tarchiveVersion = 1;\n\tclasses = {};\n"
            "\tobjectVersion = 60;\n\tobjects = {\n"
            + "\n".join(self.objects)
            + f"\n\t}};\n\trootObject = {project_id} /* Project object */;\n}}\n"
        )


SCHEME_TEMPLATE = """<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion = "1600" version = "1.7">
   <BuildAction parallelizeBuildables = "YES" buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry buildForTesting = "YES" buildForRunning = "YES" buildForProfiling = "YES" buildForArchiving = "YES" buildForAnalyzing = "YES">
            <BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{target}" BuildableName = "{product}" BlueprintName = "{name}" ReferencedContainer = "container:IvecAI.xcodeproj" />
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <TestAction buildConfiguration = "Debug" selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB" shouldUseLaunchSchemeArgsEnv = "YES"><Testables /></TestAction>
   <LaunchAction buildConfiguration = "Debug" selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB" launchStyle = "0" useCustomWorkingDirectory = "NO" ignoresPersistentStateOnLaunch = "NO" debugDocumentVersioning = "YES" debugServiceExtension = "internal" allowLocationSimulation = "YES">
      <BuildableProductRunnable runnableDebuggingMode = "0"><BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{target}" BuildableName = "{product}" BlueprintName = "{name}" ReferencedContainer = "container:IvecAI.xcodeproj" /></BuildableProductRunnable>
   </LaunchAction>
   <ProfileAction buildConfiguration = "Release" shouldUseLaunchSchemeArgsEnv = "YES" savedToolIdentifier = "" useCustomWorkingDirectory = "NO" debugDocumentVersioning = "YES"><BuildableProductRunnable runnableDebuggingMode = "0"><BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{target}" BuildableName = "{product}" BlueprintName = "{name}" ReferencedContainer = "container:IvecAI.xcodeproj" /></BuildableProductRunnable></ProfileAction>
   <AnalyzeAction buildConfiguration = "Debug" />
   <ArchiveAction buildConfiguration = "Release" revealArchiveInOrganizer = "YES" />
</Scheme>
"""


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--project-name", default="IvecAI")
    parser.add_argument("--bundle-id", default="com.ivec.ai")
    parser.add_argument("--team-id", default="CC6VQMAF97")
    parser.add_argument("--deployment-target", default="17.0")
    parser.add_argument("--marketing-version", default="0.1.0")
    parser.add_argument("--build-version", default="1")
    args = parser.parse_args()

    root = Path(__file__).resolve().parent.parent
    content = Project(
        root, args.project_name, args.bundle_id, args.team_id,
        args.deployment_target, args.marketing_version, args.build_version,
    ).generate()
    out_dir = root / f"{args.project_name}.xcodeproj"
    out_dir.mkdir(parents=True, exist_ok=True)
    (out_dir / "project.pbxproj").write_text(content, encoding="utf-8")

    schemes_dir = out_dir / "xcshareddata" / "xcschemes"
    schemes_dir.mkdir(parents=True, exist_ok=True)
    for name in (args.project_name, "IvecWatch"):
        (schemes_dir / f"{name}.xcscheme").write_text(
            SCHEME_TEMPLATE.format(name=name, target=uid("target", name), product=f"{name}.app"),
            encoding="utf-8",
        )
    print(f"generated {out_dir}/project.pbxproj")
    return 0


if __name__ == "__main__":
    sys.exit(main())
