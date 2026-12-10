"use client"; // Mark as client component, can use browser APIs and interactive features
// Import React library
import React from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { IconChevronRight, // Right arrow icon
semanticIcons, type Icon, } from "@/components/icons";
// Import internationalization hook
import { useTranslations } from 'next-intl';
// Import custom navigation components
import { NavUser, NavUserSkeleton } from "@/components/nav-user";
import { AboutDialog } from "@/components/about-dialog";
import { TianqiongMark } from "@/components/brand/tianqiong-mark";
// Import sidebar UI components
import { Sidebar, SidebarContent, SidebarFooter, SidebarHeader, SidebarMenu, SidebarMenuBadge, SidebarMenuButton, SidebarMenuItem, SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem, SidebarGroup, SidebarGroupLabel, SidebarGroupContent, SidebarNavigationPendingIndicator, useSidebar, } from "@/components/ui/sidebar";
// Import collapsible component
import { Collapsible, CollapsibleContent, CollapsibleTrigger, } from "@/components/ui/collapsible";
import { textRole } from "@/lib/typography";
import { shellOverlaySideOffsets } from "@/lib/ui/overlay-styles";
import { TOKEN_PURCHASE_URL } from "@/lib/external-links";
import { cn } from "@/lib/utils";
const AboutIcon = semanticIcons.navigation.about;
const TokenPurchaseIcon = semanticIcons.concept.website;
// Keep the framework's automatic route prefetch policy.
const sidebarLinkPrefetch = null;
// Keep the hover bridge long enough to reach the flyout while matching the shared reveal tier.
const collapsedSubmenuUnmountDelayMs = 180;
type AppSidebarNavItem = {
    title: string;
    icon: Icon;
    url?: string;
    badge?: string;
    items?: Array<{
        title: string;
        url: string;
    }>;
};
type AppSidebarNavGroup = {
    id: string;
    label?: string;
    items: AppSidebarNavItem[];
};
type AppSidebarCollapsedMenuState = {
    key: string;
    title: string;
    icon: Icon;
    items: NonNullable<AppSidebarNavItem["items"]>;
    top: number;
    left: number;
};
function isSidebarNavigationItemActive(item: AppSidebarNavItem, current: string, normalize: (path: string) => string) {
    const ownUrl = item.url ? normalize(item.url) : null;
    if (ownUrl && (ownUrl === "/" ? current === "/" : current === ownUrl || current.startsWith(ownUrl + "/")))
        return true;
    return item.items?.some((subItem) => {
        const subUrl = normalize(subItem.url);
        return current === subUrl || current.startsWith(subUrl + "/");
    }) ?? false;
}
function AppSidebarCollapsibleNavItem({ collapsedMenuKey, current, isCollapsedDesktop, item, normalize, onCollapsedMenuClose, onCollapsedMenuOpen, }: {
    collapsedMenuKey?: string;
    current: string;
    isCollapsedDesktop: boolean;
    item: AppSidebarNavItem;
    normalize: (path: string) => string;
    onCollapsedMenuClose: () => void;
    onCollapsedMenuOpen: (menu: AppSidebarCollapsedMenuState) => void;
}) {
    const isActive = isSidebarNavigationItemActive(item, current, normalize);
    const [isOpen, setIsOpen] = React.useState(isActive);
    const shouldRenderSubItems = isOpen || isActive;
    const ItemIcon = item.icon;
    const itemKey = item.url ?? item.title;
    const isCollapsedMenuOpen = collapsedMenuKey === itemKey;
    const openCollapsedMenu = React.useCallback((event: React.MouseEvent | React.FocusEvent) => {
        const rect = event.currentTarget.getBoundingClientRect();
        onCollapsedMenuOpen({
            key: itemKey,
            title: item.title,
            icon: item.icon,
            items: item.items!,
            top: rect.top,
            left: rect.right + shellOverlaySideOffsets.sidebarDesktop,
        });
    }, [item.icon, item.items, item.title, itemKey, onCollapsedMenuOpen]);
    React.useEffect(() => {
        if (isActive)
            setIsOpen(true);
    }, [isActive]);
    if (isCollapsedDesktop) {
        return (<SidebarMenuItem>
        <SidebarMenuButton type="button" aria-label={item.title} aria-expanded={isCollapsedMenuOpen} onMouseEnter={openCollapsedMenu} onMouseLeave={onCollapsedMenuClose} onFocus={openCollapsedMenu} onBlur={onCollapsedMenuClose}>
          <ItemIcon />
          <span>{item.title}</span>
          <IconChevronRight className="ml-auto"/>
        </SidebarMenuButton>
      </SidebarMenuItem>);
    }
    return (<Collapsible open={isOpen} onOpenChange={setIsOpen} className="group/collapsible">
      <SidebarMenuItem>
        <CollapsibleTrigger render={<SidebarMenuButton/>}>
            <ItemIcon />
            <span>{item.title}</span>
            <IconChevronRight className="ml-auto"/>
          </CollapsibleTrigger>
        {shouldRenderSubItems ? (<CollapsibleContent>
            <SidebarMenuSub className="relative my-1 pl-6 before:absolute before:top-1 before:bottom-1 before:left-4 before:w-px before:rounded-full before:bg-sidebar-border/60 before:content-['']">
              {item.items!.map((subItem) => {
                const subUrl = normalize(subItem.url);
                const isSubActive = current === subUrl || current.startsWith(subUrl + "/");
                return (<SidebarMenuSubItem key={subItem.title}>
                    <SidebarMenuSubButton isActive={isSubActive} render={<Link href={subItem.url} prefetch={sidebarLinkPrefetch}/>}>
                        <SidebarNavigationPendingIndicator />
                        <span>{subItem.title}</span>
                      </SidebarMenuSubButton>
                  </SidebarMenuSubItem>);
            })}
            </SidebarMenuSub>
          </CollapsibleContent>) : null}
      </SidebarMenuItem>
    </Collapsible>);
}
function AppSidebarNavigationGroup({ collapsedMenuKey, current, group, isCollapsedDesktop, normalize, onCollapsedMenuClose, onCollapsedMenuOpen, }: {
    collapsedMenuKey?: string;
    current: string;
    group: AppSidebarNavGroup;
    isCollapsedDesktop: boolean;
    normalize: (path: string) => string;
    onCollapsedMenuClose: () => void;
    onCollapsedMenuOpen: (menu: AppSidebarCollapsedMenuState) => void;
}) {
    const isActive = group.items.some(item => isSidebarNavigationItemActive(item, current, normalize));
    const [isOpen, setIsOpen] = React.useState(isActive);
    const storageKey = `skyshield.sidebar.group.${group.id}`;
    React.useEffect(() => {
        try {
            setIsOpen(isActive || window.localStorage.getItem(storageKey) === "true");
        } catch {
            setIsOpen(isActive);
        }
    }, [current, isActive, storageKey]);
    const changeOpen = (open: boolean) => {
        setIsOpen(open);
        try {
            window.localStorage.setItem(storageKey, String(open));
        } catch {
            // Storage can be disabled; the current navigation remains usable.
        }
    };
    const content = (<SidebarGroupContent>
        <SidebarMenu>
          {group.items.map((item) => {
            const isActive = isSidebarNavigationItemActive(item, current, normalize);
            const hasSubItems = item.items && item.items.length > 0;
            if (!hasSubItems) {
                if (!item.url)
                    throw new Error(`Sidebar navigation item "${item.title}" requires a route or submenu`);
                return (<SidebarMenuItem key={item.title}>
                  <SidebarMenuButton data-sidebar-has-badge={item.badge ? "true" : undefined} isActive={isActive} tooltip={item.title} render={<Link href={item.url} prefetch={sidebarLinkPrefetch}/>}>
                    <item.icon />
                    <SidebarNavigationPendingIndicator />
                    <span>{item.title}</span>
                  </SidebarMenuButton>
                  {item.badge ? <SidebarMenuBadge className="radius-badge border border-sidebar-border bg-sidebar">{item.badge}</SidebarMenuBadge> : null}
                </SidebarMenuItem>);
            }
            return (<AppSidebarCollapsibleNavItem collapsedMenuKey={collapsedMenuKey} key={item.title} current={current} isCollapsedDesktop={isCollapsedDesktop} item={item} normalize={normalize} onCollapsedMenuClose={onCollapsedMenuClose} onCollapsedMenuOpen={onCollapsedMenuOpen}/>);
          })}
        </SidebarMenu>
      </SidebarGroupContent>
    );
    if (isCollapsedDesktop || !group.label) {
        return (<SidebarGroup data-sidebar-group={group.id}>
          {group.label ? <SidebarGroupLabel>{group.label}</SidebarGroupLabel> : null}
          {content}
        </SidebarGroup>);
    }
    return (<Collapsible open={isOpen} onOpenChange={changeOpen} render={<SidebarGroup data-sidebar-group={group.id}/>}>
      <CollapsibleTrigger render={<SidebarGroupLabel interactive/>}>
        <span>{group.label}</span>
        <IconChevronRight className="ml-auto"/>
      </CollapsibleTrigger>
      {isOpen ? <CollapsibleContent>{content}</CollapsibleContent> : null}
    </Collapsible>);
}
function CollapsedSidebarSubmenu({ current, isClosing, menu, normalize, onClose, onCloseImmediately, onKeepOpen, }: {
    current: string;
    isClosing: boolean;
    menu: AppSidebarCollapsedMenuState;
    normalize: (path: string) => string;
    onClose: () => void;
    onCloseImmediately: () => void;
    onKeepOpen: () => void;
}) {
    const MenuIcon = menu.icon;
    return (<div className="fixed z-50 w-max min-w-40 max-w-56" data-sidebar-collapsed-submenu="true" onMouseEnter={onKeepOpen} onMouseLeave={onClose} onFocus={onKeepOpen} onBlur={onClose} style={{ transform: `translate3d(${menu.left}px, ${menu.top}px, 0)` }}>
      <div data-sidebar-collapsed-submenu-panel="true" className={cn("radius-overlay border border-border bg-popover p-1 text-popover-foreground shadow-md motion-reduce:animate-none", isClosing ? "animate-out fade-out-0 slide-out-to-left-1 duration-[var(--motion-duration-reveal)]" : "animate-in fade-in-0 slide-in-from-left-1 duration-[var(--motion-duration-enter)]")}>
        <div className={cn("flex max-w-full items-center gap-2 truncate px-2 py-1 text-sidebar-foreground/70", textRole.helperText)}>
          <MenuIcon className="size-4 shrink-0"/>
          <span className="truncate">{menu.title}</span>
        </div>
        <div className="flex min-w-0 flex-col gap-1">
          {menu.items.map((subItem) => {
            const subUrl = normalize(subItem.url);
            const isSubActive = current === subUrl || current.startsWith(subUrl + "/");
            return (<Link key={subItem.title} href={subItem.url} prefetch={sidebarLinkPrefetch} onClick={onCloseImmediately} className={cn("radius-control flex min-w-0 items-center px-2 py-1.5 text-sidebar-foreground/65 outline-none hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:bg-sidebar-accent focus-visible:text-sidebar-accent-foreground focus-visible:ring-2 focus-visible:ring-ring", textRole.navLabel, isSubActive && "bg-sidebar-accent text-sidebar-accent-foreground font-medium")}>
                <span className="truncate">{subItem.title}</span>
              </Link>);
        })}
        </div>
      </div>
    </div>);
}
/**
 * Application sidebar component
 * Displays the main navigation menu of the application, including user info, main menu, documents and secondary menu
 * Supports expand and collapse functionality for submenus
 * @param props - All properties of the Sidebar component
 */
export function AppSidebar({ warmup = false, ...props }: React.ComponentProps<typeof Sidebar> & {
    warmup?: boolean;
}) {
    const { state, isMobile, setOpenMobile } = useSidebar();
    const t = useTranslations('navigation');
    const pathname = usePathname();
    const normalize = (p: string) => (p !== "/" && p.endsWith("/") ? p.slice(0, -1) : p);
    const current = normalize(pathname);
    const [collapsedMenu, setCollapsedMenu] = React.useState<AppSidebarCollapsedMenuState | null>(null);
    const [isCollapsedMenuClosing, setIsCollapsedMenuClosing] = React.useState(false);
    const closeTimerRef = React.useRef<number | null>(null);
    const isCollapsedDesktop = state === "collapsed" && !isMobile;
    const clearCollapsedMenuCloseTimer = React.useCallback(() => {
        if (closeTimerRef.current) {
            window.clearTimeout(closeTimerRef.current);
            closeTimerRef.current = null;
        }
    }, []);
    const openCollapsedMenu = React.useCallback((menu: AppSidebarCollapsedMenuState) => {
        clearCollapsedMenuCloseTimer();
        setIsCollapsedMenuClosing(false);
        setCollapsedMenu(menu);
    }, [clearCollapsedMenuCloseTimer]);
    const closeCollapsedMenu = React.useCallback(() => {
        clearCollapsedMenuCloseTimer();
        setIsCollapsedMenuClosing(true);
        closeTimerRef.current = window.setTimeout(() => {
            setCollapsedMenu(null);
            setIsCollapsedMenuClosing(false);
            closeTimerRef.current = null;
        }, collapsedSubmenuUnmountDelayMs);
    }, [clearCollapsedMenuCloseTimer]);
    const closeCollapsedMenuImmediately = React.useCallback(() => {
        clearCollapsedMenuCloseTimer();
        setCollapsedMenu(null);
        setIsCollapsedMenuClosing(false);
    }, [clearCollapsedMenuCloseTimer]);
    const keepCollapsedMenuOpen = React.useCallback(() => {
        clearCollapsedMenuCloseTimer();
        setIsCollapsedMenuClosing(false);
    }, [clearCollapsedMenuCloseTimer]);
    const previousPathRef = React.useRef(current);
    React.useEffect(() => {
        if (previousPathRef.current !== current) {
            previousPathRef.current = current;
            closeCollapsedMenuImmediately();
            // Close only after router commit so cancelled mobile navigation can restore in place.
            if (isMobile)
                setOpenMobile(false);
        }
    }, [closeCollapsedMenuImmediately, current, isMobile, setOpenMobile]);
    React.useEffect(() => {
        if (!isCollapsedDesktop) {
            clearCollapsedMenuCloseTimer();
            setCollapsedMenu(null);
            setIsCollapsedMenuClosing(false);
        }
    }, [clearCollapsedMenuCloseTimer, isCollapsedDesktop]);
    React.useEffect(() => clearCollapsedMenuCloseTimer, [clearCollapsedMenuCloseTimer]);
    const user = React.useMemo(() => ({
        name: "admin",
        email: "admin@admin.com",
    }), []);
    const navGroups = React.useMemo<AppSidebarNavGroup[]>(() => [
        {
            id: 'workspace',
            label: t('workspace'),
            items: [
                {
                    title: t('overview'),
                    url: "/overview/",
                    icon: semanticIcons.navigation.overview,
                },
                {
                    title: t('assetMonitor'),
                    url: "/asset-monitor/",
                    icon: semanticIcons.navigation.assetMonitor,
                },
                {
                    title: t('search'),
                    url: "/search/",
                    icon: semanticIcons.navigation.search,
                },
            ],
        },
        {
            id: 'assetsAndRisk',
            label: t('assetsAndRisk'),
            items: [
                {
                    title: t('organization'),
                    url: "/organizations/",
                    icon: semanticIcons.concept.organization,
                },
                {
                    title: t('target'),
                    url: "/targets/",
                    icon: semanticIcons.concept.target,
                },
                {
                    title: t('assetInventory'),
                    url: "/assets/",
                    icon: semanticIcons.concept.asset,
                },
                {
                    title: t('vulnerabilities'),
                    url: "/vulnerabilities/",
                    icon: semanticIcons.concept.vulnerability,
                },
            ],
        },
        {
            id: 'aiWorkbench',
            label: t('aiWorkbench'),
            items: [
                {
                    title: t('aiChat'),
                    url: "/ai/chat/",
                    icon: semanticIcons.concept.agent,
                },
                {
                    title: t('aiInfoGather'),
                    url: "/ai/info-gather/",
                    icon: semanticIcons.concept.scan,
                },
                {
                    title: t('aiToolExecutions'),
                    url: "/ai/tool-executions/",
                    icon: semanticIcons.concept.tool,
                },
                {
                    title: t('aiTasks'),
                    url: "/ai/tasks/",
                    icon: semanticIcons.concept.scheduledScan,
                },
                {
                    title: t('aiSchedules'),
                    url: "/ai/schedules/",
                    icon: semanticIcons.action.schedule,
                },
                {
                    title: t('aiApprovals'),
                    url: "/ai/approvals/",
                    icon: semanticIcons.concept.workflow,
                },
                {
                    title: t('aiTraffic'),
                    url: "/ai/traffic/",
                    icon: semanticIcons.concept.tool,
                },
            ],
        },
        ...[
            { label: "codeAuditWorkbench", base: "/code-audit", ready: true },
            { label: "internalPentestWorkbench", base: "/internal-pentest", ready: false },
            { label: "firmwareAuditWorkbench", base: "/firmware-audit", ready: true },
        ].map(workbench => ({
            id: workbench.label,
            label: t(workbench.label),
            items: [
                ...(workbench.base === "/internal-pentest" ? [
                    { title: t('networkOverview'), url: `${workbench.base}/overview/`, icon: semanticIcons.navigation.overview },
                    { title: t('networkProjects'), url: `${workbench.base}/projects/`, icon: semanticIcons.concept.asset },
                    { title: t('networkAssets'), url: `${workbench.base}/assets/`, icon: semanticIcons.concept.workflow },
                    { title: 'BloodHound', url: `${workbench.base}/directory/`, icon: semanticIcons.concept.workflow },
                    { title: t('aiTasks'), url: `${workbench.base}/tasks/`, icon: semanticIcons.concept.scheduledScan },
                ] : workbench.base === "/firmware-audit" ? [
                    { title: "项目概况", url: `${workbench.base}/overview/`, icon: semanticIcons.navigation.overview },
                    { title: t("aiTasks"), url: `${workbench.base}/tasks/`, icon: semanticIcons.concept.scheduledScan },
                    { title: "固件项目", url: `${workbench.base}/projects/`, icon: semanticIcons.concept.asset },
                    { title: "固件漏洞", url: `${workbench.base}/vulnerabilities/`, icon: semanticIcons.concept.vulnerability },
                ] : workbench.ready ? [
                    { title: t('codeOverview'), url: `${workbench.base}/overview/`, icon: semanticIcons.navigation.overview },
                    { title: t('aiTasks'), url: `${workbench.base}/tasks/`, icon: semanticIcons.concept.scheduledScan },
                    { title: t('codeProjects'), url: `${workbench.base}/projects/`, icon: semanticIcons.concept.asset },
                ] : [
                    { title: t('aiChat'), url: `${workbench.base}/chat/`, icon: semanticIcons.concept.agent, badge: t('planned') },
                    { title: t('aiTasks'), url: `${workbench.base}/tasks/`, icon: semanticIcons.concept.scheduledScan, badge: t('planned') },
                    { title: t('aiToolExecutions'), url: `${workbench.base}/tool-executions/`, icon: semanticIcons.concept.tool, badge: t('planned') },
                ]),
            ],
        })),
        {
            id: 'scanning',
            label: t('scanning'),
            items: [
                {
                    title: t('scanHistory'),
                    url: "/scan/history/",
                    icon: semanticIcons.concept.scan,
                },
                {
                    title: t('scheduledScan'),
                    url: "/scan/scheduled/",
                    icon: semanticIcons.concept.scheduledScan,
                },
                {
                    title: t('scanConfiguration'),
                    url: "/scan/config/workflows/",
                    icon: semanticIcons.concept.workflow,
                },
            ],
        },
        {
            id: 'tools',
            label: t('tools'),
            items: [
                { title: t('repeater'), url: "/tools/repeater/", icon: semanticIcons.action.refresh },
                { title: t('notebook'), url: "/tools/notebook/", icon: semanticIcons.action.edit },
                {
                    title: t('spaceSearch'),
                    url: "/tools/space-search/",
                    icon: semanticIcons.action.search,
                },
                {
                    title: t('wordlists'),
                    url: "/tools/wordlists/",
                    icon: semanticIcons.concept.wordlist,
                },
                {
                    title: t('fingerprints'),
                    url: "/tools/fingerprints/fingerprinthub/",
                    icon: semanticIcons.concept.fingerprint,
                },
                {
                    title: t('nucleiTemplates'),
                    url: "/tools/nuclei/",
                    icon: semanticIcons.concept.nucleiRepository,
                },
            ],
        },
        {
            id: 'system',
            label: t('system'),
            items: [
                {
                    title: t('nodesManagement'),
                    url: "/settings/agents/",
                    icon: semanticIcons.concept.agent,
                },
                {
                    title: t('systemLogs'),
                    url: "/settings/system-logs/",
                    icon: semanticIcons.concept.systemLog,
                },
                {
                    title: t('databaseHealth'),
                    url: "/settings/database-health/",
                    icon: semanticIcons.concept.database,
                },
                {
                    title: t('aiSettings'),
                    icon: semanticIcons.concept.mcp,
                    items: [
                        { title: t('aiModels'), url: "/settings/ai/llm/" },
						{ title: t('aiRuntime'), url: "/settings/ai/runtime/" },
                        { title: t('aiAgents'), url: "/settings/ai/agents/" },
                        { title: t('aiNotifications'), url: "/settings/ai/notifications/" },
                        { title: t('aiToolSettings'), url: "/settings/ai/tools/" },
                        { title: t('aiInterceptSettings'), url: "/settings/ai/intercept/" },
						{ title: t('aiAssetInterceptSettings'), url: "/settings/ai/asset-intercept/" },
                        { title: t('aiSkills'), url: "/settings/ai/skills/" },
                        { title: t('aiMcp'), url: "/settings/ai/mcp/" },
                    ],
                },
                {
                    title: t('systemSettings'),
                    icon: semanticIcons.concept.apiKey,
                    items: [
                        {
                            title: t('httpProxy'),
                            url: "/settings/http-proxy/",
                        },
                        {
                            title: t('loginVisual'),
                            url: "/settings/login-visual/",
                        },
                    ],
                },
            ],
        },
    ], [t]);
    return (
    // collapsible="icon" means the sidebar can be collapsed to icon-only mode
    <Sidebar collapsible="icon" {...props}>
      {isCollapsedDesktop && collapsedMenu ? (<CollapsedSidebarSubmenu current={current} isClosing={isCollapsedMenuClosing} menu={collapsedMenu} normalize={normalize} onClose={closeCollapsedMenu} onCloseImmediately={closeCollapsedMenuImmediately} onKeepOpen={keepCollapsedMenuOpen}/>) : null}
      <SidebarHeader className="border-b-0 min-h-11 justify-center py-0.5">
        {/* Preserve the logo's vertical anchor while the shell width transitions. */}
        <Link href="/overview/" prefetch={sidebarLinkPrefetch} className="flex h-8 w-full gap-2 items-center min-w-0 overflow-hidden rounded-lg px-2.5 transition-colors duration-200 ease-linear hover:bg-sidebar-accent hover:text-sidebar-accent-foreground group-data-[collapsible=icon]:size-8 group-data-[collapsible=icon]:gap-0 group-data-[collapsible=icon]:p-0">
          <div className="flex size-8 shrink-0 items-center justify-center">
            <TianqiongMark className="size-7 shrink-0" decorative={false}/>
          </div>
          <div className="flex gap-2 items-center min-w-0 overflow-hidden transition-opacity duration-200 ease-linear group-data-[collapsible=icon]:opacity-0">
            <span className="font-semibold text-base tracking-tight truncate">
              {t("appName")}
            </span>
          </div>
        </Link>
      </SidebarHeader>

      {/* Sidebar main content area */}
      <SidebarContent>
        {navGroups.map((group) => (<AppSidebarNavigationGroup collapsedMenuKey={collapsedMenu?.key} current={current} group={group} isCollapsedDesktop={isCollapsedDesktop} key={group.id} normalize={normalize} onCollapsedMenuClose={closeCollapsedMenu} onCollapsedMenuOpen={openCollapsedMenu}/>))}
      </SidebarContent>

      {/* Sidebar footer */}
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              tooltip={t('tokenPurchase')}
              render={<a href={TOKEN_PURCHASE_URL} target="_blank" rel="noopener noreferrer"/>}
            >
              <TokenPurchaseIcon />
              <span>{t('tokenPurchase')}</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
          <SidebarMenuItem>
            <AboutDialog>
              <SidebarMenuButton tooltip={t('about')}>
                <AboutIcon />
                <span>{t('about')}</span>
              </SidebarMenuButton>
            </AboutDialog>
          </SidebarMenuItem>
        </SidebarMenu>
        {warmup ? <NavUserSkeleton /> : <NavUser user={user}/>}
      </SidebarFooter>
    </Sidebar>);
}
