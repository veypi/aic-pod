#include "ui.h"

#include <stdio.h>
#include <string.h>
#include <math.h>

#include "freertos/FreeRTOS.h"
#include "esp_heap_caps.h"
#include "esp_lv_adapter.h"
#include "lvgl.h"
#include "misc/cache/instance/lv_image_cache.h"

/* Full GB2312 simplified CJK fonts generated from NotoSansSC (OFL). */
extern const lv_font_t lv_font_cjk_16;
extern const lv_font_t lv_font_cjk_14;

#define COL_BG          0x05080F
#define COL_CYAN        0x22D3EE
#define COL_BLUE        0x38BDF8
#define COL_VIOLET      0xA78BFA
#define COL_AMBER       0xF59E0B
#define COL_MUTED       0x64748B
#define COL_WHITE       0xF8FAFC

/* 360x360 圆屏垂直排布：头像(156px)→名字→下方唯一槽位（文字或对话按钮互斥二选一）。 */
#define HALO_Y_OFS      (-52)  /* avatar vertical center offset: center y=128, spans 50..206 */
#define NAME_Y_OFS      40     /* center y=220 */
#define SLOT_Y_OFS      86     /* shared text/button center y=266 */
#define HALO_SIZE       336    /* outermost screen-perimeter halo ring diameter */

static lv_obj_t *s_scr;
static lv_obj_t *s_main_view;
static lv_obj_t *s_clock_view;

static lv_obj_t *s_ring_track;
static lv_obj_t *s_arc_a;
static lv_obj_t *s_arc_b;
static lv_obj_t *s_hold_arc;
static lv_obj_t *s_avatar_img;
static lv_obj_t *s_name_lbl;
static lv_obj_t *s_sub_lbl;
static lv_obj_t *s_talk_btn;
static lv_obj_t *s_talk_btn_lbl;
static bool s_conv_active = false;
static lv_obj_t *s_icon_left;
static lv_obj_t *s_icon_right;

static lv_obj_t *s_toast_box;
static lv_obj_t *s_toast_title;
static lv_obj_t *s_toast_num;
static lv_obj_t *s_toast_bar;

static lv_obj_t *s_clock_arc;
static lv_obj_t *s_clock_name;
static lv_obj_t *s_clock_time;
static lv_obj_t *s_clock_date;
static lv_obj_t *s_clock_bat;

static lv_image_dsc_t s_avatar_dsc;
static uint16_t *s_avatar_px;

static char s_status_buf[64] = "正在启动…";
static char s_sub_buf[512] = "";
static char s_assist_acc[512] = "";
static int s_sub_kind = 0; /* 0=status, 1=user, 2=assistant */
static int64_t s_sub_until_ms = 0;
static int64_t s_toast_until_ms = 0;

static volatile int s_lvl_mic = 0;
static volatile int s_lvl_spk = 0;
static float s_mic_ema = 0.0f;
static float s_spk_ema = 0.0f;

static ui_phase_t s_phase = UI_PHASE_BOOT;
static uint32_t s_phase_t0 = 0;
static ui_view_t s_view = UI_VIEW_MAIN;

/* Gesture tracking */
static bool s_pressed = false;
static bool s_hold_fired = false;
static bool s_swallow = false;
static lv_indev_t *s_indev = NULL;
static lv_point_t s_pt0 = {0, 0};
static lv_point_t s_sub_pt0 = {0, 0};
static uint32_t s_pt_ms = 0;

static void (*s_action_cb)(ui_action_t act, int arg, void *user) = NULL;
static void *s_action_user = NULL;

static void ui_show_view_impl(ui_view_t v);
static void emit_action(ui_action_t act, int arg);
static void refresh_talk_slot(void);

static void apply_talk_button_style(void) {
    if (!s_talk_btn || !s_talk_btn_lbl) return;
    lv_label_set_text(s_talk_btn_lbl, s_conv_active ? "结束对话" : "开始对话");
    uint32_t bg = s_conv_active ? 0x7C3AED : 0x0284C7;
    uint32_t bg_press = s_conv_active ? 0x6D28D9 : 0x0369A1;
    uint32_t border = s_conv_active ? 0xA78BFA : 0x38BDF8;
    lv_obj_set_style_bg_color(s_talk_btn, lv_color_hex(bg), 0);
    lv_obj_set_style_bg_color(s_talk_btn, lv_color_hex(bg_press), LV_PART_MAIN | LV_STATE_PRESSED);
    lv_obj_set_style_border_color(s_talk_btn, lv_color_hex(border), 0);
}

/* 名字下方槽位互斥：有状态/字幕文字时只显示文字，否则只显示「开始/结束对话」按钮。 */
static void refresh_talk_slot(void) {
    if (!s_sub_lbl || !s_talk_btn) return;
    if (s_sub_kind != 0 || s_status_buf[0] != '\0') {
        lv_obj_remove_flag(s_sub_lbl, LV_OBJ_FLAG_HIDDEN);
        lv_obj_add_flag(s_talk_btn, LV_OBJ_FLAG_HIDDEN);
    } else {
        lv_obj_add_flag(s_sub_lbl, LV_OBJ_FLAG_HIDDEN);
        lv_obj_remove_flag(s_talk_btn, LV_OBJ_FLAG_HIDDEN);
        apply_talk_button_style();
    }
}

static void on_sub_event(lv_event_t *e) {
    lv_event_code_t code = lv_event_get_code(e);
    if (code == LV_EVENT_PRESSED) {
        emit_action(UI_ACT_USER_ACTIVE, 0);
        if (s_indev) lv_indev_get_point(s_indev, &s_sub_pt0);
    } else if (code == LV_EVENT_CLICKED && s_conv_active) {
        lv_point_t p = s_sub_pt0;
        if (s_indev) lv_indev_get_point(s_indev, &p);
        int dx = p.x - s_sub_pt0.x, dy = p.y - s_sub_pt0.y;
        if (dx < 0) dx = -dx;
        if (dy < 0) dy = -dy;
        /* 字幕区域轻点也可结束当前对话；位移大视为滑动手势忽略。 */
        if (dx < 25 && dy < 25) emit_action(UI_ACT_TAP, 0);
    }
}

static void on_talk_btn_event(lv_event_t *e) {
    lv_event_code_t code = lv_event_get_code(e);
    if (code == LV_EVENT_PRESSED) {
        /* 按钮不是 s_scr 的透传目标，需自行唤醒背光并保证退出时钟页。 */
        emit_action(UI_ACT_USER_ACTIVE, 0);
    } else if (code == LV_EVENT_CLICKED) {
        emit_action(UI_ACT_TAP, 0);
    }
}

static void emit_action(ui_action_t act, int arg) {
    if (s_action_cb) s_action_cb(act, arg, s_action_user);
}

static int64_t now_ms_local(void) {
    return (int64_t)lv_tick_get();
}

static void clean_box(lv_obj_t *o) {
    lv_obj_set_style_bg_grad_dir(o, LV_GRAD_DIR_NONE, 0);
    lv_obj_set_style_bg_grad_opa(o, LV_OPA_TRANSP, 0);
    lv_obj_set_style_bg_opa(o, LV_OPA_TRANSP, 0);
    lv_obj_set_style_border_width(o, 0, 0);
    lv_obj_set_style_outline_width(o, 0, 0);
    lv_obj_set_style_shadow_width(o, 0, 0);
    lv_obj_set_style_pad_all(o, 0, 0);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_CLICKABLE);
}

static lv_obj_t *make_label(lv_obj_t *parent, const lv_font_t *font, uint32_t color, int align, int x, int y) {
    lv_obj_t *l = lv_label_create(parent);
    lv_obj_set_style_text_font(l, font, 0);
    lv_obj_set_style_text_color(l, lv_color_hex(color), 0);
    lv_obj_set_style_bg_opa(l, LV_OPA_TRANSP, 0);
    lv_obj_set_style_text_align(l, LV_TEXT_ALIGN_CENTER, 0);
    lv_obj_remove_flag(l, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_align(l, align, x, y);
    return l;
}

static lv_obj_t *make_halo_arc(lv_obj_t *parent, bool show_track) {
    lv_obj_t *a = lv_arc_create(parent);
    lv_obj_set_size(a, HALO_SIZE, HALO_SIZE);
    lv_obj_align(a, LV_ALIGN_CENTER, 0, 0); /* outermost screen ring, centered on whole screen */
    lv_arc_set_range(a, 0, 360);
    lv_arc_set_bg_angles(a, 0, 360);
    lv_arc_set_angles(a, 0, 360);
    lv_obj_remove_flag(a, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_remove_flag(a, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_style_bg_opa(a, LV_OPA_TRANSP, LV_PART_KNOB);
    if (show_track) {
        lv_obj_set_style_arc_color(a, lv_color_hex(0x0E1A2E), LV_PART_MAIN);
        lv_obj_set_style_arc_width(a, 5, LV_PART_MAIN);
        lv_obj_set_style_arc_opa(a, LV_OPA_COVER, LV_PART_MAIN);
        lv_obj_set_style_arc_opa(a, LV_OPA_TRANSP, LV_PART_INDICATOR);
        lv_obj_set_style_arc_width(a, 0, LV_PART_INDICATOR);
    } else {
        lv_obj_set_style_arc_opa(a, LV_OPA_TRANSP, LV_PART_MAIN);
        lv_obj_set_style_arc_width(a, 5, LV_PART_INDICATOR);
        lv_obj_set_style_arc_color(a, lv_color_hex(COL_CYAN), LV_PART_INDICATOR);
        lv_obj_set_style_arc_rounded(a, true, LV_PART_INDICATOR);
    }
    return a;
}

/* ---- Internal (lock-held or LVGL task) render helpers ---- */

/* 单行字幕跟随语音：只保留当前宽度内能完整放下的最新尾部，前面旧字直接滚掉。 */
#define SUB_LINE_MAX_W  228

static void render_subtitle(const char *txt, uint32_t color) {
    const char *p = txt ? txt : "";
    size_t n = strlen(p);
    /* 先收敛到最后 84 字节（约 28 个汉字），再按像素宽度裁到单行刚好放下。 */
    if (n > 84) {
        p = txt + n - 84;
        while (*p && ((unsigned char)*p & 0xC0) == 0x80) p++;
    }
    lv_point_t sz = {0, 0};
    while (*p) {
        lv_text_get_size(&sz, p, &lv_font_cjk_16, 0, 0, LV_COORD_MAX, LV_TEXT_FLAG_NONE);
        if (sz.x <= SUB_LINE_MAX_W) break;
        p++;
        while (*p && ((unsigned char)*p & 0xC0) == 0x80) p++;
    }
    lv_label_set_text(s_sub_lbl, p);
    lv_obj_set_style_text_color(s_sub_lbl, lv_color_hex(color), 0);
    refresh_talk_slot();
}

static void status_color_for_phase(uint32_t *out) {
    switch (s_phase) {
        case UI_PHASE_OFFLINE: *out = COL_AMBER; break;
        case UI_PHASE_MUTED: *out = 0x94A3B8; break;
        default: *out = 0x7DD3FC; break;
    }
}

static void update_top_icons(void) {
    if (s_phase == UI_PHASE_MUTED) {
        lv_label_set_text(s_icon_right, LV_SYMBOL_MUTE);
        lv_obj_remove_flag(s_icon_right, LV_OBJ_FLAG_HIDDEN);
    } else {
        lv_obj_add_flag(s_icon_right, LV_OBJ_FLAG_HIDDEN);
    }
}

static void set_arc_appearance(lv_obj_t *arc, uint32_t color, int opa, int width) {
    lv_obj_set_style_arc_color(arc, lv_color_hex(color), LV_PART_INDICATOR);
    lv_obj_set_style_arc_opa(arc, (lv_opa_t)opa, LV_PART_INDICATOR);
    lv_obj_set_style_arc_width(arc, width, LV_PART_INDICATOR);
}

static void animate_halo(uint32_t now) {
    float t = (float)(now - s_phase_t0) / 1000.0f;
    int mic = (int)(s_mic_ema + 0.5f);
    int spk = (int)(s_spk_ema + 0.5f);

    /* Smooth levels toward target (target updated by audio tasks) */
    s_mic_ema += ((float)s_lvl_mic - s_mic_ema) * 0.35f;
    s_spk_ema += ((float)s_lvl_spk - s_spk_ema) * 0.30f;

    switch (s_phase) {
        case UI_PHASE_BOOT: {
            int a0 = (int)fmodf(t * 180.0f, 360.0f);
            lv_arc_set_angles(s_arc_a, a0, a0 + 110);
            lv_arc_set_angles(s_arc_b, 360 - a0, 360 - a0 + 50);
            set_arc_appearance(s_arc_a, COL_BLUE, 255, 5);
            set_arc_appearance(s_arc_b, COL_VIOLET, 180, 4);
            break;
        }
        case UI_PHASE_IDLE: {
            float pulse = 0.5f + 0.5f * sinf(t * 2.0f);
            int opa = 90 + (int)(pulse * 110.0f);
            int w = 4 + mic / 14;
            if (w > 10) w = 10;
            lv_arc_set_angles(s_arc_a, 0, 360);
            lv_arc_set_angles(s_arc_b, 0, 0);
            set_arc_appearance(s_arc_a, COL_BLUE, opa, w);
            break;
        }
        case UI_PHASE_LISTENING: {
            int w = 5 + mic / 8;
            if (w > 14) w = 14;
            lv_arc_set_angles(s_arc_a, 0, 360);
            lv_arc_set_angles(s_arc_b, 0, 360);
            set_arc_appearance(s_arc_a, COL_CYAN, 255, w);
            set_arc_appearance(s_arc_b, COL_BLUE, 70 + mic, 2);
            break;
        }
        case UI_PHASE_THINKING: {
            int a0 = (int)fmodf(t * 260.0f, 360.0f);
            lv_arc_set_angles(s_arc_a, a0, a0 + 100);
            lv_arc_set_angles(s_arc_b, a0 + 150, a0 + 195);
            set_arc_appearance(s_arc_a, COL_BLUE, 255, 5);
            set_arc_appearance(s_arc_b, COL_VIOLET, 170, 4);
            break;
        }
        case UI_PHASE_SPEAKING: {
            float beat = 0.5f + 0.5f * sinf(t * 5.0f);
            int energy = spk * 3;
            if (energy > 180) energy = 180;
            int w = 4 + (energy / 22);
            if (w > 14) w = 14;
            int opa = 170 + energy / 3;
            if (opa > 255) opa = 255;
            lv_arc_set_angles(s_arc_a, 0, 360);
            lv_arc_set_angles(s_arc_b, 0, 360);
            set_arc_appearance(s_arc_a, COL_VIOLET, opa, w);
            set_arc_appearance(s_arc_b, COL_CYAN, 40 + (int)(beat * 90), 2);
            break;
        }
        case UI_PHASE_MUTED: {
            lv_arc_set_angles(s_arc_a, 0, 360);
            lv_arc_set_angles(s_arc_b, 0, 0);
            set_arc_appearance(s_arc_a, COL_MUTED, 120, 3);
            break;
        }
        case UI_PHASE_OFFLINE: {
            int a0 = (int)fmodf(t * 90.0f, 360.0f);
            lv_arc_set_angles(s_arc_a, a0, a0 + 150);
            lv_arc_set_angles(s_arc_b, 0, 0);
            set_arc_appearance(s_arc_a, COL_AMBER, 220, 5);
            break;
        }
    }
}

static void ui_tick_cb(lv_timer_t *timer) {
    (void)timer;
    uint32_t now = lv_tick_get();
    animate_halo(now);

    /* Hold-to-shutdown progress ring */
    if (s_pressed && !s_swallow && s_indev && !s_hold_fired) {
        uint32_t el = now - s_pt_ms;
        lv_point_t p = s_pt0;
        lv_indev_get_point(s_indev, &p);
        int dx = p.x - s_pt0.x, dy = p.y - s_pt0.y;
        if (dx < 0) dx = -dx;
        if (dy < 0) dy = -dy;
        if (dx > 24 || dy > 24) {
            lv_obj_add_flag(s_hold_arc, LV_OBJ_FLAG_HIDDEN);
        } else if (el >= 2000) {
            s_hold_fired = true;
            lv_obj_add_flag(s_hold_arc, LV_OBJ_FLAG_HIDDEN);
            emit_action(UI_ACT_SHUTDOWN_HOLD, 0);
        } else if (el >= 300) {
            int end_a = (int)(el * 360 / 2000);
            if (end_a < 2) end_a = 2;
            lv_obj_remove_flag(s_hold_arc, LV_OBJ_FLAG_HIDDEN);
            lv_arc_set_angles(s_hold_arc, 0, end_a);
            set_arc_appearance(s_hold_arc, 0xFB7185, 255, 6);
        }
    }

    /* Subtitle timeout returns to status */
    if (s_sub_kind != 0 && now_ms_local() >= s_sub_until_ms) {
        s_sub_kind = 0;
        uint32_t col;
        status_color_for_phase(&col);
        render_subtitle(s_status_buf, col);
    }

    /* Toast timeout */
    if (s_toast_until_ms != 0 && now_ms_local() >= s_toast_until_ms) {
        s_toast_until_ms = 0;
        lv_obj_add_flag(s_toast_box, LV_OBJ_FLAG_HIDDEN);
    }
}

static void on_scr_event(lv_event_t *e) {
    lv_event_code_t code = lv_event_get_code(e);
    if (code == LV_EVENT_PRESSED) {
        lv_indev_t *in = lv_event_get_indev(e);
        if (in) s_indev = in;
        lv_point_t p = {0, 0};
        if (in) lv_indev_get_point(in, &p);
        s_pt0 = p;
        s_pt_ms = lv_tick_get();
        s_pressed = true;
        s_hold_fired = false;
        s_swallow = (s_view != UI_VIEW_MAIN);
        if (s_swallow) ui_show_view_impl(UI_VIEW_MAIN);
        emit_action(UI_ACT_USER_ACTIVE, 0);
        return;
    }
    if (code == LV_EVENT_RELEASED) {
        s_pressed = false;
        lv_obj_add_flag(s_hold_arc, LV_OBJ_FLAG_HIDDEN);
        if (s_swallow) { s_swallow = false; return; }
        if (s_hold_fired) return;

        lv_point_t p = s_pt0;
        if (s_indev) lv_indev_get_point(s_indev, &p);
        int dx = p.x - s_pt0.x, dy = p.y - s_pt0.y;
        int ax = dx < 0 ? -dx : dx;
        int ay = dy < 0 ? -dy : dy;
        if (ax >= 45 && ax * 10 >= ay * 12) {
            /* Horizontal swipe switches agent */
            if (dx < 0) emit_action(UI_ACT_AGENT_NEXT, 0);
            else emit_action(UI_ACT_AGENT_PREV, 0);
        } else if (ay >= 45 && ay * 10 >= ax * 12) {
            /* Vertical swipe: left half controls volume, right half controls brightness */
            bool left_half = (s_pt0.x < 180);
            bool up = (dy < 0);
            if (left_half) emit_action(UI_ACT_VOLUME_STEP, up ? 10 : -10);
            else emit_action(UI_ACT_BRIGHT_STEP, up ? 15 : -15);
        }
        /* 背景轻点不再进入/退出对话，避免切头像、调音量时误触；只认底部对话按钮。 */
    }
}

static void ui_show_view_impl(ui_view_t v) {
    s_view = v;
    if (v == UI_VIEW_CLOCK) {
        lv_obj_remove_flag(s_clock_view, LV_OBJ_FLAG_HIDDEN);
        lv_obj_add_flag(s_main_view, LV_OBJ_FLAG_HIDDEN);
    } else {
        lv_obj_add_flag(s_clock_view, LV_OBJ_FLAG_HIDDEN);
        lv_obj_remove_flag(s_main_view, LV_OBJ_FLAG_HIDDEN);
    }
}

/* ---- Public API (thread-safe via adapter lock) ---- */

int ui_init(void) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return 0;

    s_scr = lv_obj_create(NULL);
    lv_obj_set_style_bg_grad_dir(s_scr, LV_GRAD_DIR_NONE, 0);
    lv_obj_set_style_bg_grad_opa(s_scr, LV_OPA_TRANSP, 0);
    lv_obj_set_style_bg_color(s_scr, lv_color_hex(COL_BG), 0);
    lv_obj_set_style_bg_opa(s_scr, LV_OPA_COVER, 0);
    lv_obj_set_style_border_width(s_scr, 0, 0);
    lv_obj_set_style_outline_width(s_scr, 0, 0);
    lv_obj_set_style_shadow_width(s_scr, 0, 0);
    lv_obj_set_style_pad_all(s_scr, 0, 0);
    lv_obj_remove_flag(s_scr, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_add_event_cb(s_scr, on_scr_event, LV_EVENT_PRESSED, NULL);
    lv_obj_add_event_cb(s_scr, on_scr_event, LV_EVENT_RELEASED, NULL);

    /* Main view */
    s_main_view = lv_obj_create(s_scr);
    lv_obj_set_size(s_main_view, 360, 360);
    lv_obj_center(s_main_view);
    clean_box(s_main_view);

    /* Halo ring group container for clean alignment */
    s_ring_track = make_halo_arc(s_main_view, true);
    s_arc_a = make_halo_arc(s_main_view, false);
    s_arc_b = make_halo_arc(s_main_view, false);
    s_hold_arc = make_halo_arc(s_main_view, false);
    lv_obj_add_flag(s_hold_arc, LV_OBJ_FLAG_HIDDEN);

    s_avatar_px = heap_caps_malloc(UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t), MALLOC_CAP_SPIRAM);
    memset(&s_avatar_dsc, 0, sizeof(s_avatar_dsc));
    s_avatar_img = lv_image_create(s_main_view);
    lv_obj_set_size(s_avatar_img, UI_AVATAR_PX, UI_AVATAR_PX);
    lv_obj_align(s_avatar_img, LV_ALIGN_CENTER, 0, HALO_Y_OFS);
    lv_obj_set_style_bg_opa(s_avatar_img, LV_OPA_TRANSP, 0);
    lv_obj_remove_flag(s_avatar_img, LV_OBJ_FLAG_CLICKABLE);

    s_name_lbl = make_label(s_main_view, &lv_font_cjk_16, COL_WHITE, LV_ALIGN_CENTER, 0, NAME_Y_OFS);
    lv_label_set_text(s_name_lbl, "伊可");

    s_sub_lbl = make_label(s_main_view, &lv_font_cjk_16, 0x7DD3FC, LV_ALIGN_CENTER, 0, SLOT_Y_OFS);
    lv_obj_set_width(s_sub_lbl, SUB_LINE_MAX_W);
    lv_obj_set_height(s_sub_lbl, 22);
    lv_label_set_long_mode(s_sub_lbl, LV_LABEL_LONG_MODE_CLIP);
    lv_label_set_text(s_sub_lbl, s_status_buf);
    lv_obj_add_flag(s_sub_lbl, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_add_event_cb(s_sub_lbl, on_sub_event, LV_EVENT_PRESSED, NULL);
    lv_obj_add_event_cb(s_sub_lbl, on_sub_event, LV_EVENT_CLICKED, NULL);

    /* 下方专属「开始对话」胶囊按钮：只有点击它才切换对话，全屏其它区域不触发。 */
    s_talk_btn = lv_btn_create(s_main_view);
    lv_obj_set_size(s_talk_btn, 152, 40);
    lv_obj_align(s_talk_btn, LV_ALIGN_CENTER, 0, SLOT_Y_OFS);
    lv_obj_remove_flag(s_talk_btn, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_add_flag(s_talk_btn, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_set_style_radius(s_talk_btn, 20, 0);
    lv_obj_set_style_border_width(s_talk_btn, 1, 0);
    lv_obj_set_style_bg_grad_dir(s_talk_btn, LV_GRAD_DIR_NONE, 0);
    lv_obj_set_style_bg_grad_opa(s_talk_btn, LV_OPA_TRANSP, 0);
    lv_obj_set_style_bg_opa(s_talk_btn, LV_OPA_COVER, 0);
    lv_obj_set_style_shadow_width(s_talk_btn, 0, 0);
    lv_obj_set_style_pad_all(s_talk_btn, 0, 0);
    apply_talk_button_style();
    lv_obj_add_event_cb(s_talk_btn, on_talk_btn_event, LV_EVENT_PRESSED, NULL);
    lv_obj_add_event_cb(s_talk_btn, on_talk_btn_event, LV_EVENT_CLICKED, NULL);

    s_talk_btn_lbl = make_label(s_talk_btn, &lv_font_cjk_16, COL_WHITE, LV_ALIGN_CENTER, 0, 0);
    apply_talk_button_style();
    refresh_talk_slot();

    s_icon_left = make_label(s_main_view, &lv_font_montserrat_14, 0x34D399, LV_ALIGN_TOP_MID, -26, 28);
    lv_obj_add_flag(s_icon_left, LV_OBJ_FLAG_HIDDEN);
    s_icon_right = make_label(s_main_view, &lv_font_montserrat_14, 0x94A3B8, LV_ALIGN_TOP_MID, 26, 28);
    lv_obj_add_flag(s_icon_right, LV_OBJ_FLAG_HIDDEN);

    /* Toast / meter overlay on main view */
    s_toast_box = lv_obj_create(s_main_view);
    lv_obj_set_size(s_toast_box, 172, 96);
    lv_obj_align(s_toast_box, LV_ALIGN_CENTER, 0, HALO_Y_OFS);
    clean_box(s_toast_box);
    lv_obj_set_style_bg_color(s_toast_box, lv_color_hex(0x0B1324), 0);
    lv_obj_set_style_bg_opa(s_toast_box, (lv_opa_t)235, 0);
    lv_obj_set_style_radius(s_toast_box, 26, 0);
    lv_obj_add_flag(s_toast_box, LV_OBJ_FLAG_HIDDEN);

    s_toast_title = make_label(s_toast_box, &lv_font_cjk_16, 0xE2E8F0, LV_ALIGN_CENTER, 0, 0);
    s_toast_num = make_label(s_toast_box, &lv_font_montserrat_28, COL_WHITE, LV_ALIGN_CENTER, 0, 2);
    s_toast_bar = lv_bar_create(s_toast_box);
    lv_obj_set_size(s_toast_bar, 116, 6);
    lv_obj_align(s_toast_bar, LV_ALIGN_CENTER, 0, 32);
    lv_obj_set_style_bg_color(s_toast_bar, lv_color_hex(0x1E293B), LV_PART_MAIN);
    lv_obj_set_style_bg_color(s_toast_bar, lv_color_hex(COL_CYAN), LV_PART_INDICATOR);
    lv_obj_set_style_bg_opa(s_toast_bar, LV_OPA_COVER, LV_PART_MAIN);
    lv_obj_set_style_bg_opa(s_toast_bar, LV_OPA_COVER, LV_PART_INDICATOR);
    lv_obj_set_style_pad_all(s_toast_bar, 0, LV_PART_MAIN);
    lv_obj_set_style_radius(s_toast_bar, 4, LV_PART_MAIN);
    lv_bar_set_range(s_toast_bar, 0, 100);
    lv_obj_remove_flag(s_toast_bar, LV_OBJ_FLAG_CLICKABLE);

    /* Clock view */
    s_clock_view = lv_obj_create(s_scr);
    lv_obj_set_size(s_clock_view, 360, 360);
    lv_obj_center(s_clock_view);
    clean_box(s_clock_view);

    s_clock_arc = lv_arc_create(s_clock_view);
    lv_obj_set_size(s_clock_arc, 308, 308);
    lv_obj_center(s_clock_arc);
    lv_arc_set_range(s_clock_arc, 0, 60);
    lv_arc_set_bg_angles(s_clock_arc, 0, 360);
    lv_obj_remove_flag(s_clock_arc, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_remove_flag(s_clock_arc, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_style_bg_opa(s_clock_arc, LV_OPA_TRANSP, LV_PART_KNOB);
    lv_obj_set_style_arc_color(s_clock_arc, lv_color_hex(0x0B1528), LV_PART_MAIN);
    lv_obj_set_style_arc_width(s_clock_arc, 4, LV_PART_MAIN);
    lv_obj_set_style_arc_color(s_clock_arc, lv_color_hex(0x1D4ED8), LV_PART_INDICATOR);
    lv_obj_set_style_arc_width(s_clock_arc, 3, LV_PART_INDICATOR);
    lv_arc_set_value(s_clock_arc, 0);

    s_clock_name = make_label(s_clock_view, &lv_font_cjk_14, 0x64748B, LV_ALIGN_CENTER, 0, -84);
    lv_label_set_text(s_clock_name, "伊可");
    s_clock_time = make_label(s_clock_view, &lv_font_montserrat_48, COL_WHITE, LV_ALIGN_CENTER, 0, -12);
    lv_label_set_text(s_clock_time, "--:--");
    s_clock_date = make_label(s_clock_view, &lv_font_cjk_16, 0x94A3B8, LV_ALIGN_CENTER, 0, 46);
    lv_label_set_text(s_clock_date, "时间同步中…");
    s_clock_bat = make_label(s_clock_view, &lv_font_montserrat_14, 0x64748B, LV_ALIGN_CENTER, 0, 94);
    lv_label_set_text(s_clock_bat, "");

    lv_obj_add_flag(s_clock_view, LV_OBJ_FLAG_HIDDEN);

    lv_screen_load(s_scr);
    lv_timer_create(ui_tick_cb, 40, NULL);
    esp_lv_adapter_unlock();
    return 1;
}

void ui_set_action_cb(void (*cb)(ui_action_t act, int arg, void *user), void *user) {
    s_action_cb = cb;
    s_action_user = user;
}

void ui_set_agent_name(const char *name) {
    if (!name || !name[0]) return;
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    lv_label_set_text(s_name_lbl, name);
    lv_label_set_text(s_clock_name, name);
    esp_lv_adapter_unlock();
}

void ui_set_agent(const char *name, const uint16_t *pixels565) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    if (name && name[0]) {
        lv_label_set_text(s_name_lbl, name);
        lv_label_set_text(s_clock_name, name);
    }
    if (pixels565 && s_avatar_px) {
        memcpy(s_avatar_px, pixels565, UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t));
        s_avatar_dsc.header.magic = LV_IMAGE_HEADER_MAGIC;
        s_avatar_dsc.header.cf = LV_COLOR_FORMAT_RGB565;
        s_avatar_dsc.header.w = UI_AVATAR_PX;
        s_avatar_dsc.header.h = UI_AVATAR_PX;
        s_avatar_dsc.header.stride = UI_AVATAR_PX * 2;
        s_avatar_dsc.data_size = UI_AVATAR_PX * UI_AVATAR_PX * sizeof(uint16_t);
        s_avatar_dsc.data = (const uint8_t *)s_avatar_px;
        /* Same descriptor pointer reused: drop LVGL image cache or it shows stale pixels. */
        lv_image_cache_drop(&s_avatar_dsc);
        lv_image_set_src(s_avatar_img, &s_avatar_dsc);
        lv_obj_invalidate(s_avatar_img);
    }
    esp_lv_adapter_unlock();
}

void ui_set_phase(ui_phase_t phase) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    if (phase != s_phase) {
        s_phase = phase;
        s_phase_t0 = lv_tick_get();
    }
    update_top_icons();
    esp_lv_adapter_unlock();
}

void ui_set_status(const char *text) {
    if (!text) return;
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    snprintf(s_status_buf, sizeof(s_status_buf), "%s", text);
    if (s_sub_kind == 0) {
        uint32_t col;
        status_color_for_phase(&col);
        render_subtitle(s_status_buf, col);
    }
    esp_lv_adapter_unlock();
}

void ui_set_conversation_active(bool active) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    if (s_conv_active != active) {
        s_conv_active = active;
        apply_talk_button_style();
    }
    refresh_talk_slot();
    esp_lv_adapter_unlock();
}

void ui_set_user_text(const char *text) {
    if (!text || !text[0]) return;
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    snprintf(s_sub_buf, sizeof(s_sub_buf), "%s", text);
    s_sub_kind = 1;
    s_sub_until_ms = now_ms_local() + 12000;
    render_subtitle(s_sub_buf, 0x67E8F9);
    esp_lv_adapter_unlock();
}

void ui_clear_assist(void) {
    s_assist_acc[0] = '\0';
    s_sub_buf[0] = '\0';
    if (!s_sub_lbl) return;
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    s_sub_kind = 0;
    uint32_t col;
    status_color_for_phase(&col);
    render_subtitle(s_status_buf, col);
    esp_lv_adapter_unlock();
}

void ui_append_assist(const char *delta) {
    if (!delta || !delta[0]) return;
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;

    if (s_sub_kind != 2) s_assist_acc[0] = '\0';
    size_t cur = strlen(s_assist_acc);
    size_t dl = strlen(delta);
    if (cur + dl >= sizeof(s_assist_acc)) {
        size_t keep = cur > 200 ? 200 : cur;
        memmove(s_assist_acc, s_assist_acc + cur - keep, keep + 1);
        cur = strlen(s_assist_acc);
    }
    strncat(s_assist_acc, delta, sizeof(s_assist_acc) - cur - 1);

    /* Keep tail buffer; render_subtitle trims to one visible pixel-width line. */
    snprintf(s_sub_buf, sizeof(s_sub_buf), "%s", s_assist_acc);
    size_t n = strlen(s_sub_buf);
    if (n > 84) {
        size_t start = n - 84;
        while (start < n && ((unsigned char)s_sub_buf[start] & 0xC0) == 0x80) start++;
        memmove(s_sub_buf, s_sub_buf + start, n - start + 1);
    }
    s_sub_kind = 2;
    s_sub_until_ms = now_ms_local() + 12000;
    render_subtitle(s_sub_buf, COL_WHITE);
    esp_lv_adapter_unlock();
}

void ui_set_assist_full(const char *text) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    snprintf(s_assist_acc, sizeof(s_assist_acc), "%s", text ? text : "");
    snprintf(s_sub_buf, sizeof(s_sub_buf), "%s", s_assist_acc);
    size_t n = strlen(s_sub_buf);
    if (n > 84) {
        size_t start = n - 84;
        while (start < n && ((unsigned char)s_sub_buf[start] & 0xC0) == 0x80) start++;
        memmove(s_sub_buf, s_sub_buf + start, n - start + 1);
    }
    s_sub_kind = text && text[0] ? 2 : 0;
    s_sub_until_ms = now_ms_local() + 15000;
    uint32_t col = COL_WHITE;
    if (s_sub_kind == 0) status_color_for_phase(&col);
    render_subtitle(s_sub_kind ? s_sub_buf : s_status_buf, col);
    esp_lv_adapter_unlock();
}

void ui_set_audio_levels(int mic_pct, int spk_pct) {
    if (mic_pct < 0) mic_pct = 0;
    if (mic_pct > 100) mic_pct = 100;
    if (spk_pct < 0) spk_pct = 0;
    if (spk_pct > 100) spk_pct = 100;
    s_lvl_mic = mic_pct;
    s_lvl_spk = spk_pct;
}

void ui_set_power_meta(int bat_pct, bool charging) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    if (charging) {
        lv_label_set_text(s_icon_left, LV_SYMBOL_CHARGE);
        lv_obj_set_style_text_color(s_icon_left, lv_color_hex(0x34D399), 0);
        lv_obj_remove_flag(s_icon_left, LV_OBJ_FLAG_HIDDEN);
    } else if (bat_pct >= 0 && bat_pct < 20) {
        lv_label_set_text(s_icon_left, LV_SYMBOL_BATTERY_EMPTY);
        lv_obj_set_style_text_color(s_icon_left, lv_color_hex(COL_AMBER), 0);
        lv_obj_remove_flag(s_icon_left, LV_OBJ_FLAG_HIDDEN);
    } else {
        lv_obj_add_flag(s_icon_left, LV_OBJ_FLAG_HIDDEN);
    }

    char bbuf[40];
    if (bat_pct >= 0) {
        const char *sym = LV_SYMBOL_BATTERY_FULL;
        if (charging) sym = LV_SYMBOL_CHARGE;
        else if (bat_pct < 15) sym = LV_SYMBOL_BATTERY_EMPTY;
        else if (bat_pct < 40) sym = LV_SYMBOL_BATTERY_1;
        else if (bat_pct < 70) sym = LV_SYMBOL_BATTERY_2;
        else if (bat_pct < 95) sym = LV_SYMBOL_BATTERY_3;
        snprintf(bbuf, sizeof(bbuf), "%s %d%%", sym, bat_pct);
        lv_label_set_text(s_clock_bat, bbuf);
    }
    esp_lv_adapter_unlock();
}

void ui_show_meter(const char *label_cn, int value_pct, uint32_t color_hex) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    if (value_pct < 0) value_pct = 0;
    if (value_pct > 100) value_pct = 100;
    lv_label_set_text(s_toast_title, label_cn ? label_cn : "");
    lv_obj_set_style_text_color(s_toast_title, lv_color_hex(0xE2E8F0), 0);
    lv_obj_align(s_toast_title, LV_ALIGN_CENTER, 0, -24);
    char num[16];
    snprintf(num, sizeof(num), "%d", value_pct);
    lv_label_set_text(s_toast_num, num);
    lv_obj_remove_flag(s_toast_num, LV_OBJ_FLAG_HIDDEN);
    lv_obj_remove_flag(s_toast_bar, LV_OBJ_FLAG_HIDDEN);
    lv_obj_set_style_bg_color(s_toast_bar, lv_color_hex(color_hex), LV_PART_INDICATOR);
    lv_bar_set_value(s_toast_bar, value_pct, LV_ANIM_OFF);
    lv_obj_remove_flag(s_toast_box, LV_OBJ_FLAG_HIDDEN);
    s_toast_until_ms = now_ms_local() + 1500;
    esp_lv_adapter_unlock();
}

void ui_show_toast(const char *text, uint32_t color_hex) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    lv_label_set_text(s_toast_title, text ? text : "");
    lv_obj_set_style_text_color(s_toast_title, lv_color_hex(color_hex), 0);
    lv_obj_align(s_toast_title, LV_ALIGN_CENTER, 0, 0);
    lv_obj_add_flag(s_toast_num, LV_OBJ_FLAG_HIDDEN);
    lv_obj_add_flag(s_toast_bar, LV_OBJ_FLAG_HIDDEN);
    lv_obj_remove_flag(s_toast_box, LV_OBJ_FLAG_HIDDEN);
    s_toast_until_ms = now_ms_local() + 1500;
    esp_lv_adapter_unlock();
}

void ui_set_clock_text(const char *hhmm, const char *date_cn, int sec) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    lv_label_set_text(s_clock_time, hhmm ? hhmm : "--:--");
    lv_label_set_text(s_clock_date, date_cn ? date_cn : "");
    if (sec < 0) sec = 0;
    if (sec > 60) sec = 60;
    lv_arc_set_value(s_clock_arc, sec);
    esp_lv_adapter_unlock();
}

void ui_show_view(ui_view_t v) {
    if (esp_lv_adapter_lock(-1) != ESP_OK) return;
    ui_show_view_impl(v);
    esp_lv_adapter_unlock();
}

ui_view_t ui_current_view(void) {
    return s_view;
}
