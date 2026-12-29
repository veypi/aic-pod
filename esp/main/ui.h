#pragma once

#include <stdint.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

#define UI_AVATAR_PX 156

typedef enum {
    UI_PHASE_BOOT = 0,
    UI_PHASE_IDLE,
    UI_PHASE_LISTENING,
    UI_PHASE_THINKING,
    UI_PHASE_SPEAKING,
    UI_PHASE_MUTED,
    UI_PHASE_OFFLINE,
} ui_phase_t;

typedef enum {
    UI_VIEW_MAIN = 0,
    UI_VIEW_CLOCK = 1,
} ui_view_t;

typedef enum {
    UI_ACT_USER_ACTIVE = 0,   /* any touch-down: wake backlight / exit clock view */
    UI_ACT_TAP,               /* 下方「开始/结束对话」按钮点击（全屏背景轻点不再触发对话） */
    UI_ACT_VOLUME_STEP,       /* arg: +10 / -10 (left-half vertical swipe) */
    UI_ACT_BRIGHT_STEP,       /* arg: +15 / -15 (right-half vertical swipe) */
    UI_ACT_AGENT_PREV,        /* swipe right: previous agent */
    UI_ACT_AGENT_NEXT,        /* swipe left: next agent */
    UI_ACT_SHUTDOWN_HOLD,     /* 2s long-press ring completed: request safe shutdown */
} ui_action_t;

int ui_init(void);

void ui_set_action_cb(void (*cb)(ui_action_t act, int arg, void *user), void *user);

void ui_set_agent(const char *name, const uint16_t *pixels565);
void ui_set_agent_name(const char *name);
void ui_set_phase(ui_phase_t phase);
void ui_set_status(const char *text);
void ui_set_conversation_active(bool active);

void ui_set_user_text(const char *text);
void ui_clear_assist(void);
void ui_append_assist(const char *delta);
void ui_set_assist_full(const char *text);

/* Lock-free level inputs (0..100) called from audio tasks; timer smooths them into halo motion. */
void ui_set_audio_levels(int mic_pct, int spk_pct);

void ui_set_power_meta(int bat_pct, bool charging);

/* Temporary center overlay feedback. */
void ui_show_meter(const char *label_cn, int value_pct, uint32_t color_hex);
void ui_show_toast(const char *text, uint32_t color_hex);

/* Clock dial view. */
void ui_set_clock_text(const char *hhmm, const char *date_cn, int sec);
void ui_show_view(ui_view_t v);
ui_view_t ui_current_view(void);

#ifdef __cplusplus
}
#endif
