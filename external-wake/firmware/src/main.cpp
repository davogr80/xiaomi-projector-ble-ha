#include <Arduino.h>
#include <esp_bt.h>
#include <esp_bt_main.h>
#include <esp_gap_ble_api.h>
#include <esp_bt_device.h>
#include <esp_system.h>
#include <esp32-hal-bt.h>

// MiProjLAS2: same on-air payload as the owner's Flipper. No eFuse writes.
static uint8_t data31[]={0x02,0x01,0x05,0x03,0xff,0x00,0x01,0x06,0x08,0x4d,0x49,0x20,0x52,0x43,0x03,0x03,0x12,0x18,0x04,0x0d,0x04,0x05,0x00,0x02,0x0a,0x00,0x04,0xfe,0x98,0x05,0x45};
static_assert(sizeof(data31)==31);
#include "remote_local.h"
static esp_ble_adv_params_t params={};
enum Phase {FAILED,CONFIGURING,READY,STARTING,ACTIVE,STOPPING,DONE};
static volatile Phase phase=FAILED;
static void gap(esp_gap_ble_cb_event_t event,esp_ble_gap_cb_param_t *p){
 if(event==ESP_GAP_BLE_ADV_DATA_RAW_SET_COMPLETE_EVT && phase==CONFIGURING) phase=p->adv_data_raw_cmpl.status==ESP_BT_STATUS_SUCCESS?READY:FAILED;
 if(event==ESP_GAP_BLE_ADV_START_COMPLETE_EVT && phase==STARTING) phase=p->adv_start_cmpl.status==ESP_BT_STATUS_SUCCESS?ACTIVE:FAILED;
 if(event==ESP_GAP_BLE_ADV_STOP_COMPLETE_EVT && phase==STOPPING) phase=p->adv_stop_cmpl.status==ESP_BT_STATUS_SUCCESS?DONE:FAILED;
}
void setup(){
 Serial.begin(115200);Serial.setTimeout(300);
 uint8_t base[6],derived[6];
 memcpy(base,remote,6);
 // Four universal addresses on the standard C3 build. Check the actual result.
 base[5]-=2;
 if(esp_base_mac_addr_set(base)!=ESP_OK || esp_read_mac(derived,ESP_MAC_BT)!=ESP_OK) return;
 if(memcmp(derived,remote,6)){
  base[5]+=1;
  if(esp_base_mac_addr_set(base)!=ESP_OK || esp_read_mac(derived,ESP_MAC_BT)!=ESP_OK || memcmp(derived,remote,6)) return;
 }
 if(!btStart() || esp_bluedroid_init()!=ESP_OK || esp_bluedroid_enable()!=ESP_OK) return;
 auto addr=esp_bt_dev_get_address();if(!addr || memcmp(addr,remote,6)) return;
 params.adv_int_min=params.adv_int_max=160; // 100 ms as validated with the Pi
 params.adv_type=ADV_TYPE_NONCONN_IND;params.own_addr_type=BLE_ADDR_TYPE_PUBLIC;
 params.channel_map=ADV_CHNL_ALL;params.adv_filter_policy=ADV_FILTER_ALLOW_SCAN_ANY_CON_ANY;
 if(esp_ble_gap_register_callback(gap)!=ESP_OK)return;
 phase=CONFIGURING;
 if(esp_ble_gap_config_adv_data_raw(data31,sizeof(data31))!=ESP_OK)phase=FAILED;
}
void loop(){
 static uint32_t last=0;
 delay(5); if(!Serial.available())return;
 String line=Serial.readStringUntil('\n');line.trim();
 if(line=="PING"){Serial.println(phase==READY?"XIAO_READY":"NOT_READY");return;}
 if(line!="WAKE" || phase!=READY || (last && millis()-last<60000)){Serial.println("REJECTED");return;}
 last=millis();phase=STARTING;
 if(esp_ble_gap_start_advertising(&params)!=ESP_OK)phase=FAILED;
 while(phase==STARTING && millis()-last<2000)delay(5);
 if(phase!=ACTIVE){Serial.println("START_FAILED");delay(100);ESP.restart();return;}
 Serial.println("RADIO_ON");delay(12000);phase=STOPPING;
 if(esp_ble_gap_stop_advertising()!=ESP_OK)phase=FAILED;
 uint32_t t=millis();while(phase==STOPPING && millis()-t<1500)delay(5);
 if(phase!=DONE){Serial.println("STOP_FAILED");delay(100);ESP.restart();return;}
 phase=READY;Serial.println("RADIO_OFF");
}
