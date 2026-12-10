//go:build darwin

// Menu bar item and window lifecycle for the macOS admin app. Called from tray_darwin.go.
#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>

extern void goTrayAction(int tag);

enum { TagStatus = 0, TagOpen = 1, TagPair = 2, TagStart = 3, TagStop = 4, TagLog = 5, TagRole = 6, TagQuit = 9 };

static NSWindow *tdWindow;
static NSStatusItem *tdItem;
static NSMenuItem *tdStatusLine, *tdStart, *tdStop, *tdPair, *tdLog;
static int tdAgent; // 1 when this Mac is an agent of another hub

@interface TDTarget : NSObject
- (void)act:(NSMenuItem *)sender;
@end
@implementation TDTarget
- (void)act:(NSMenuItem *)sender { goTrayAction((int)sender.tag); }
@end
static TDTarget *tdTarget;

static void tdHide(void) {
	[tdWindow orderOut:nil];
	[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory]; // no Dock icon while hidden
}

void tdShowWindow(void) {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
	[tdWindow makeKeyAndOrderFront:nil];
	[NSApp activateIgnoringOtherApps:YES];
}

static NSMenuItem *addItem(NSMenu *m, NSString *title, int tag, NSString *key) {
	NSMenuItem *it = [[NSMenuItem alloc] initWithTitle:title action:@selector(act:) keyEquivalent:key];
	it.target = tdTarget;
	it.tag = tag;
	[m addItem:it];
	return it;
}

// Standard app + Edit menus, so Cmd-C / Cmd-V / Cmd-Q work in the window.
static void tdMainMenu(void) {
	NSMenu *bar = [NSMenu new];
	NSMenuItem *appItem = [NSMenuItem new];
	[bar addItem:appItem];
	NSMenu *app = [NSMenu new];
	[app addItemWithTitle:@"Close Window" action:@selector(performClose:) keyEquivalent:@"w"];
	[app addItem:[NSMenuItem separatorItem]];
	NSMenuItem *quit = addItem(app, @"Quit TabletDeck", TagQuit, @"q");
	(void)quit;
	appItem.submenu = app;

	NSMenuItem *editItem = [NSMenuItem new];
	[bar addItem:editItem];
	NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit"];
	[edit addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
	[edit addItem:[NSMenuItem separatorItem]];
	[edit addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
	[edit addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
	[edit addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
	[edit addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
	editItem.submenu = edit;
	[NSApp setMainMenu:bar];
}

// tdSetup runs on the main thread after webview created its window and delegates.
void tdSetup(void *win, int background) {
	tdWindow = (__bridge NSWindow *)win;
	tdTarget = [TDTarget new];

	// Closing the window hides it; the menu bar item keeps the app alive.
	// Added to webview's own delegate classes so webview keeps working unchanged.
	Class wd = object_getClass(tdWindow.delegate);
	class_addMethod(wd, @selector(windowShouldClose:), imp_implementationWithBlock(^BOOL(id self, NSWindow *w) {
		tdHide();
		return NO;
	}), "c@:@");
	Class ad = object_getClass(NSApp.delegate);
	class_addMethod(ad, @selector(applicationShouldHandleReopen:hasVisibleWindows:),
		imp_implementationWithBlock(^BOOL(id self, NSApplication *a, BOOL visible) {
			tdShowWindow();
			return YES;
		}), "c@:@c");

	tdMainMenu();

	tdItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
	NSImage *img = [NSImage imageWithSystemSymbolName:@"rectangle.grid.2x2" accessibilityDescription:@"TabletDeck"];
	img.template = YES;
	tdItem.button.image = img;
	tdItem.button.toolTip = @"TabletDeck";

	NSMenu *m = [NSMenu new];
	m.autoenablesItems = NO;
	tdStatusLine = addItem(m, @"Checking hub…", TagStatus, @"");
	tdStatusLine.enabled = NO;
	[m addItem:[NSMenuItem separatorItem]];
	addItem(m, @"Open TabletDeck", TagOpen, @"");
	tdPair = addItem(m, @"Pair a Device…", TagPair, @"");
	[m addItem:[NSMenuItem separatorItem]];
	tdStart = addItem(m, @"Start Hub", TagStart, @"");
	tdStop = addItem(m, @"Stop Hub", TagStop, @"");
	tdLog = addItem(m, @"Show Hub Log", TagLog, @"");
	[m addItem:[NSMenuItem separatorItem]];
	addItem(m, @"Hub or Agent…", TagRole, @"");
	addItem(m, @"Quit TabletDeck", TagQuit, @"");
	tdItem.menu = m;

	if (background) {
		tdHide();
	}
}

// tdSetStatus may be called from any thread.
void tdSetStatus(const char *text, int running) {
	NSString *s = [NSString stringWithUTF8String:text];
	dispatch_async(dispatch_get_main_queue(), ^{
		tdStatusLine.title = s;
		NSString *what = tdAgent ? @"Agent" : @"Hub";
		tdStart.title = [NSString stringWithFormat:running ? @"Restart %@" : @"Start %@", what];
		tdStop.title = [NSString stringWithFormat:@"Stop %@", what];
		tdLog.title = [NSString stringWithFormat:@"Show %@ Log", what];
		tdPair.hidden = tdAgent ? YES : NO;
		tdStop.enabled = running ? YES : NO;
		NSString *sym = running ? @"rectangle.grid.2x2" : @"rectangle.grid.2x2.fill";
		NSImage *img = [NSImage imageWithSystemSymbolName:sym accessibilityDescription:@"TabletDeck"];
		img.template = YES;
		tdItem.button.image = img;
		tdItem.button.appearsDisabled = running ? NO : YES;
	});
}

// tdSetRole switches the menu between the hub's items and the agent's.
void tdSetRole(int agent) {
	dispatch_async(dispatch_get_main_queue(), ^{ tdAgent = agent; tdPair.hidden = agent ? YES : NO; });
}
