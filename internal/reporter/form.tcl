if {[catch {package require Tk}]} {exit 2}
wm title . "SZU 宿舍电量提醒配置"
wm protocol . WM_DELETE_WINDOW {exit 0}
set i 0
foreach label {房间号 楼栋ID 内网IP/client Server酱SendKey 拉取最近天数 每日提醒小时 低电量阈值} {
    ttk::label .l$i -text $label
    ttk::entry .e$i -width 38 -textvariable field($i)
    if {$i == 3} {.e$i configure -show *}
    grid .l$i .e$i -padx 8 -pady 5 -sticky w
    incr i
}
ttk::checkbutton .daily -text 每天定时提醒 -variable field(7)
ttk::checkbutton .dry -text 演练模式（不发送微信） -variable field(8)
grid .daily .dry -sticky w -padx 8
ttk::label .help -text {校内网查看 selectList.do 请求的 roomName、roomId 和 client。}
grid .help -columnspan 2 -padx 8 -pady 8
ttk::button .save -text 保存 -command {set action save}
ttk::button .run -text 保存并运行 -command {set action run}
grid .save .run -pady 8
if {$field(9) ne ""} {tk_messageBox -icon error -message $field(9)}
vwait action
puts $action
for {set i 0} {$i < 9} {incr i} {
    binary scan [encoding convertto utf-8 $field($i)] H* value
    puts $value
}
exit 0
