/* Minimal WebKitGTK 4.1 probe: load a URL, report console messages, failed
 * loads, a page-side diagnostics object, and a PNG snapshot.
 *
 *   probe <url> <wait-seconds> <snapshot.png>
 *
 * The page-side script is installed at document start in all frames and records
 * uncaught errors, unhandled rejections, and resource-load failures.
 */
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <jsc/jsc.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static WebKitWebView *view;
static char *snapshot_path;
static gboolean done = FALSE;

static const char *DIAG_JS =
"try{"
"  window.__wk = {errors:[],rejections:[],resources:[],notes:[]};"
"  window.addEventListener('error', function(e){"
"    var t = e.target;"
"    if (t && t !== window && t.tagName) {"
"      window.__wk.resources.push({tag:t.tagName,src:t.src||t.href||'',msg:e.message||''});"
"    } else {"
"      window.__wk.errors.push({msg:String(e.message||e.error||'?'),src:e.filename||'',line:e.lineno||0,col:e.colno||0,stack:String((e.error&&e.error.stack)||'')});"
"    }"
"  }, true);"
"  window.addEventListener('unhandledrejection', function(e){"
"    var r = e.reason; window.__wk.rejections.push({msg:String((r&&(r.stack||r.message))||r)});"
"  });"
"  window.addEventListener('securitypolicyviolation', function(e){"
"    window.__wk.notes.push('CSP '+e.violatedDirective+' blocked '+e.blockedURI+' at '+e.sourceFile+':'+e.lineNumber);"
"  });"
"  document.addEventListener('DOMContentLoaded', function(){window.__wk.notes.push('DOMContentLoaded');});"
"  window.addEventListener('load', function(){window.__wk.notes.push('load');});"
"  window.__wk.notes.push('document-start script ran');"
"}catch(_e){}";

static const char *REPORT_JS =
"(function(){var d=window.__wk||{};var bt=document.body?document.body.textContent.replace(/\\s+/g,' ').slice(0,400):'';"
"var els=document.querySelectorAll('*').length;var vis=0;var walk=document.querySelectorAll('body *');"
"for(var i=0;i<walk.length&&i<4000;i++){var r=walk[i].getBoundingClientRect();if(r.width>40&&r.height>20)vis++;}"
"return JSON.stringify({title:document.title,boot:typeof window.__DSH_BOOT__,scripts:document.scripts.length,"
"elements:els,bigBoxes:vis,bodyTextLen:(document.body?document.body.textContent.length:-1),bodyText:bt,"
"htmlLen:document.documentElement.outerHTML.length,readyState:document.readyState,"
"errors:d.errors||[],rejections:d.rejections||[],resources:d.resources||[],notes:d.notes||[]});})()";

static gboolean on_load_failed(WebKitWebView *v, WebKitLoadEvent e, const char *uri, GError *err, gpointer u) {
	(void)v; (void)u;
	fprintf(stderr, "[load-failed] uri=%s kind=%d error=%s\n", uri ? uri : "(null)", e, err->message);
	fflush(stderr);
	return FALSE;
}

static void on_web_process_terminated(WebKitWebView *v, WebKitWebProcessTerminationReason r, gpointer u) {
	(void)v; (void)u;
	fprintf(stderr, "[web-process-terminated] reason=%d\n", (int)r);
	fflush(stderr);
}

static void snapshot_done(GObject *o, GAsyncResult *res, gpointer u) {
	(void)u;
	GError *err = NULL;
	cairo_surface_t *surface = webkit_web_view_get_snapshot_finish(WEBKIT_WEB_VIEW(o), res, &err);
	if (!surface) {
		fprintf(stderr, "[snapshot] failed: %s\n", err ? err->message : "?");
	} else if (cairo_surface_write_to_png(surface, snapshot_path) != CAIRO_STATUS_SUCCESS) {
		fprintf(stderr, "[snapshot] png write failed\n");
	} else {
		fprintf(stderr, "[snapshot] wrote %s\n", snapshot_path);
	}
	if (surface) cairo_surface_destroy(surface);
	gtk_main_quit();
}

static void report_done(GObject *o, GAsyncResult *res, gpointer u) {
	(void)u;
	GError *err = NULL;
	JSCValue *value = webkit_web_view_evaluate_javascript_finish(WEBKIT_WEB_VIEW(o), res, &err);
	if (!value) {
		fprintf(stderr, "[report] eval failed: %s\n", err ? err->message : "?");
		webkit_web_view_get_snapshot(view, WEBKIT_SNAPSHOT_REGION_VISIBLE,
			WEBKIT_SNAPSHOT_OPTIONS_NONE, NULL, snapshot_done, NULL);
		return;
	}
	char *json = jsc_value_to_string(value);
	fprintf(stderr, "[report] %s\n", json ? json : "(null)");
	fflush(stderr);
	g_free(json);
	g_object_unref(value);
	webkit_web_view_get_snapshot(view, WEBKIT_SNAPSHOT_REGION_VISIBLE,
		WEBKIT_SNAPSHOT_OPTIONS_NONE, NULL, snapshot_done, NULL);
}

static gboolean report_now(gpointer u) {
	(void)u;
	webkit_web_view_evaluate_javascript(view, REPORT_JS, -1, NULL, NULL, NULL,
		report_done, NULL);
	return G_SOURCE_REMOVE;
}

static void on_load_changed(WebKitWebView *v, WebKitLoadEvent e, gpointer u) {
	(void)u;
	const char *names[] = {"STARTED", "REDIRECTED", "COMMITTED", "FINISHED"};
	fprintf(stderr, "[load] %s %s\n", names[e], webkit_web_view_get_uri(v));
	fflush(stderr);
	if (e == WEBKIT_LOAD_FINISHED) g_timeout_add_seconds(6, report_now, NULL);
}

int main(int argc, char **argv) {
	if (argc < 4) { fprintf(stderr, "usage: %s <url> <wait> <png>\n", argv[0]); return 2; }
	const char *url = argv[1];
	int wait = atoi(argv[2]);
	snapshot_path = argv[3];

	gtk_init(&argc, &argv);
	GtkWidget *win = gtk_window_new(GTK_WINDOW_TOPLEVEL);
	gtk_window_set_default_size(GTK_WINDOW(win), 1280, 800);

	WebKitUserContentManager *ucm = webkit_user_content_manager_new();
	webkit_user_content_manager_add_script(ucm, webkit_user_script_new(
		DIAG_JS, WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
		WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START, NULL, NULL));
	view = WEBKIT_WEB_VIEW(webkit_web_view_new_with_user_content_manager(ucm));

	WebKitSettings *settings = webkit_web_view_get_settings(view);
	webkit_settings_set_enable_write_console_messages_to_stdout(settings, TRUE);

	g_signal_connect(view, "load-failed", G_CALLBACK(on_load_failed), NULL);
	g_signal_connect(view, "load-changed", G_CALLBACK(on_load_changed), NULL);
	g_signal_connect(view, "web-process-terminated", G_CALLBACK(on_web_process_terminated), NULL);

	gtk_container_add(GTK_CONTAINER(win), GTK_WIDGET(view));
	gtk_widget_show_all(win);
	fprintf(stderr, "[probe] loading %s\n", url);
	fflush(stderr);
	webkit_web_view_load_uri(view, url);

	/* Hard timeout: dump what we have even if the load never finishes. */
	g_timeout_add_seconds(wait > 4 ? wait : 4, report_now, NULL);
	gtk_main();
	return 0;
}