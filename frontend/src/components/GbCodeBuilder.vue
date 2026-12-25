<template>
  <div class="gb-code-builder">
    <!-- 继承开关（分组 / 设备场景） -->
    <div v-if="canInherit" class="inherit-row">
      <el-checkbox v-model="inherit" @change="onInheritChange">沿用平台前缀（中心 8 位 + 行业 2 位 + 网络 1 位）</el-checkbox>
      <el-tag size="mini" :type="inherit ? 'success' : 'info'">{{ inherit ? '已继承平台' : '自定义' }}</el-tag>
    </div>

    <!-- 码段条 -->
    <div class="code-strip">
      <div
        v-for="c in cells"
        :key="c.key"
        class="code-cell"
        :class="{ active: active === c.key, locked: isLocked(c.key) }"
        @click="active = c.key"
      >
        <i v-if="isLocked(c.key)" class="el-icon-lock lock" />
        <span class="val">{{ c.val }}</span>
        <span class="lab">{{ c.label }}</span>
      </div>
    </div>

    <!-- 码段解读 -->
    <div class="decoded">
      中心编码 <b>{{ center8 }}</b>（{{ centerDesc }}） ·
      行业 <b>{{ seg.industry }}</b>（{{ industryName }}） ·
      类型 <b>{{ seg.type }}</b>（{{ typeName }}） ·
      网络 <b>{{ seg.network }}</b>（{{ networkName }}） ·
      序号 <b>{{ seg.seq || '—' }}</b>
    </div>

    <!-- 按段编辑 -->
    <div class="editor">
      <div class="editor-head">
        <div>
          <span class="ttl">{{ editorTitle }}</span>
          <span class="hint">{{ editorHint }}</span>
        </div>
        <el-tag v-if="lockTip" size="mini" type="warning">{{ lockTip }}</el-tag>
      </div>
      <div class="editor-body">
        <div v-if="lockNote" class="lock-note">{{ lockNote }}</div>
        <template v-else>
          <!-- 省 / 市 / 区 -->
          <el-select
            v-if="isCivil"
            :value="civilValue"
            filterable
            :placeholder="civilPlaceholder"
            style="width: 100%"
            @change="onCivilChange"
          >
            <el-option
              v-for="o in civilOptions"
              :key="o.code"
              :label="o.code + '　' + o.name"
              :value="o.code"
            />
          </el-select>

          <!-- 基层接入单位 -->
          <div v-else-if="active === 'unit'" class="seq-row">
            <el-input v-model="seg.unit" maxlength="2" style="width: 110px" @input="onUnitInput" />
            <span class="tip-text">两位数字；不是基层接入单位时填 00</span>
          </div>

          <!-- 行业 / 类型 / 网络（字典） -->
          <el-select
            v-else-if="active === 'industry' || active === 'type' || active === 'network'"
            :value="seg[active]"
            filterable
            style="width: 100%"
            @change="onSegPick(active, $event)"
          >
            <el-option
              v-for="o in dictOptions"
              :key="o.code"
              :label="o.code + '　' + o.name + (o.note ? '（' + o.note + '）' : '')"
              :value="o.code"
            />
          </el-select>

          <!-- 序号 -->
          <div v-else-if="active === 'seq'" class="seq-row">
            <el-input
              v-model="seg.seq"
              maxlength="6"
              style="width: 130px"
              :disabled="autoSeq"
              placeholder="000001"
              @input="onSeqInput"
            />
            <el-checkbox v-if="allowAutoSeq" v-model="autoSeq" @change="onAutoSeqChange">自动分配（保存时按前缀取下一个序号）</el-checkbox>
            <span v-if="!allowAutoSeq" class="tip-text">6 位数字，同一前缀下唯一</span>
          </div>
        </template>
      </div>
    </div>

    <!-- 实时校验 -->
    <div class="checks">
      <div v-for="(c, i) in checkList" :key="i" class="chk" :class="c.t">
        <i :class="checkIcon(c.t)" />
        <span>{{ c.text }}</span>
      </div>
    </div>
  </div>
</template>

<script>
import { civilChildren } from '@/api/catalog'
import { getGBCodeDicts } from '@/api/gbcode'

const SCENE_INFO = {
  platform: { typeMode: 'platform', fixedType: '', inherit: false },
  business: { typeMode: 'fixed', fixedType: '215', inherit: true },
  virtual: { typeMode: 'fixed', fixedType: '216', inherit: true },
  device: { typeMode: 'device', fixedType: '', inherit: true }
}

const SEG_INFO = {
  province: { key: 'province', label: '省级 1-2', title: '省级编码（1–2 位）', hint: '选择省 / 直辖市 / 自治区' },
  city: { key: 'city', label: '市级 3-4', title: '市级编码（3–4 位）', hint: '选择所属地市；不设市级填 00' },
  district: { key: 'district', label: '区级 5-6', title: '区级编码（5–6 位）', hint: '选择所属区县；不设区级填 00' },
  unit: { key: 'unit', label: '基层 7-8', title: '基层接入单位（7–8 位）', hint: '两位数字，非基层单位填 00' },
  industry: { key: 'industry', label: '行业 9-10', title: '行业编码（9–10 位）', hint: '按接入类型从国标字典选' },
  type: { key: 'type', label: '类型 11-13', title: '类型编码（11–13 位）', hint: '由场景决定可选范围；分组场景锁定' },
  network: { key: 'network', label: '网络 14', title: '网络标识（第 14 位）', hint: '按实际部署网络选' },
  seq: { key: 'seq', label: '序号 15-20', title: '序号（15–20 位）', hint: '6 位数字，同一前缀下唯一' }
}

function pad2(v) {
  return String(v || '').replace(/\D/g, '').slice(0, 2).padStart(2, '0')
}

export default {
  name: 'GbCodeBuilder',
  props: {
    value: { type: String, default: '' },
    scene: { type: String, default: 'platform' }, // platform | business | virtual | device
    platformCode: { type: String, default: '' },
    allowAutoSeq: { type: Boolean, default: false },
    autoSeqDefault: { type: Boolean, default: true }
  },
  data() {
    return {
      dicts: { industry: [], network: [], scenes: [] },
      provinces: [],
      cities: [],
      districts: [],
      seg: { province: '', city: '', district: '', unit: '00', industry: '00', type: '', network: '0', seq: '000001' },
      inherit: false,
      autoSeq: false,
      active: 'type'
    }
  },
  computed: {
    meta() {
      return SCENE_INFO[this.scene] || SCENE_INFO.platform
    },
    canInherit() {
      return this.meta.inherit && /^\d{20}$/.test(this.platformCode || '')
    },
    isGroupScene() {
      return this.scene === 'business' || this.scene === 'virtual'
    },
    center8() {
      const cityPart = this.seg.city ? this.seg.city.slice(2, 4) : '00'
      const distPart = this.seg.district ? this.seg.district.slice(4, 6) : '00'
      return (this.seg.province || '00') + cityPart + distPart + pad2(this.seg.unit || '00')
    },
    centerDesc() {
      const parts = []
      const p = this.provinces.find((o) => o.code === this.seg.province)
      const c = this.cities.find((o) => o.code === this.seg.city)
      const d = this.districts.find((o) => o.code === this.seg.district)
      if (p) parts.push(p.name)
      if (c) parts.push(c.name)
      if (d) parts.push(d.name)
      if (!parts.length) return '未选择行政区划'
      let s = parts.join(' / ')
      if (this.seg.unit && this.seg.unit !== '00') s += ' / 基层单位 ' + this.seg.unit
      return s
    },
    industryName() {
      const it = this.dicts.industry.find((o) => o.code === this.seg.industry)
      return it ? it.name : '未知'
    },
    typeName() {
      const it = this.sceneTypes.find((o) => o.code === this.seg.type)
      return it ? it.name : '未知'
    },
    networkName() {
      const it = this.dicts.network.find((o) => o.code === this.seg.network)
      return it ? it.name : '未知'
    },
    sceneTypes() {
      const s = this.dicts.scenes.find((x) => x.key === this.scene)
      return (s && s.types) || []
    },
    dictOptions() {
      if (this.active === 'industry') return this.dicts.industry
      if (this.active === 'network') return this.dicts.network
      return this.sceneTypes
    },
    cells() {
      return [
        { key: 'province', val: this.seg.province || '00', label: '省级 1-2' },
        { key: 'city', val: this.seg.city ? this.seg.city.slice(2, 4) : '00', label: '市级 3-4' },
        { key: 'district', val: this.seg.district ? this.seg.district.slice(4, 6) : '00', label: '区级 5-6' },
        { key: 'unit', val: pad2(this.seg.unit || '00'), label: '基层 7-8' },
        { key: 'industry', val: this.seg.industry || '00', label: '行业 9-10' },
        { key: 'type', val: this.seg.type || '---', label: '类型 11-13' },
        { key: 'network', val: this.seg.network || '0', label: '网络 14' },
        { key: 'seq', val: this.autoSeq ? '自动' : (this.seg.seq || '------'), label: '序号 15-20' }
      ]
    },
    isCivil() {
      return ['province', 'city', 'district'].includes(this.active)
    },
    civilValue() {
      if (this.active === 'province') return this.seg.province
      if (this.active === 'city') return this.seg.city
      return this.seg.district
    },
    civilOptions() {
      if (this.active === 'province') return this.provinces
      if (this.active === 'city') return this.cities
      return this.districts
    },
    civilPlaceholder() {
      if (this.active === 'province') return '选择省 / 直辖市 / 自治区'
      if (this.active === 'city') return '选择所属地市（不设市级可清空）'
      return '选择所属区县（不设区级可清空）'
    },
    editorTitle() {
      const info = SEG_INFO[this.active]
      return info ? info.title : ''
    },
    editorHint() {
      const info = SEG_INFO[this.active]
      return info ? info.hint : ''
    },
    lockTip() {
      if (this.meta.typeMode === 'fixed' && this.active === 'type') return '场景锁定 ' + this.meta.fixedType
      if (this.canInherit && this.inherit && ['province', 'city', 'district', 'unit', 'industry', 'network'].includes(this.active)) {
        return '继承平台前缀'
      }
      return ''
    },
    lockNote() {
      if (this.meta.typeMode === 'fixed' && this.active === 'type') {
        const t = this.dictOptions.find((o) => o.code === this.meta.fixedType)
        return `当前场景「${this.scene === 'business' ? '业务分组（根）' : '虚拟组织（子分组）'}」的类型编码固定为 ${this.meta.fixedType}（${t ? t.name : ''}），不可修改。`
      }
      if (this.canInherit && this.inherit && ['province', 'city', 'district', 'unit', 'industry', 'network'].includes(this.active)) {
        return `当前勾选了「沿用平台前缀」，该码段取自平台国标编号 ${this.platformCode}。取消上方勾选即可逐段自定义。`
      }
      return ''
    },
    computedCode() {
      if (this.isGroupScene && this.autoSeq && this.inherit) return ''
      if (!this.seg.province) return ''
      if (!/^\d{6}$/.test(this.seg.seq || '') && !this.autoSeq) return ''
      return this.center8 + this.seg.industry + this.seg.type + this.seg.network + this.seg.seq
    },
    valid() {
      return !this.checkList.some((c) => c.t === 'bad')
    },
    checkList() {
      const list = []
      // 格式
      if (this.isGroupScene && this.autoSeq && this.inherit) {
        list.push({ t: 'info', text: '序号由系统在保存时按前缀顺序分配（留空）' })
      } else if (this.computedCode && /^\d{20}$/.test(this.computedCode)) {
        list.push({ t: 'ok', text: '格式正确：20 位纯数字' })
      } else {
        list.push({ t: 'bad', text: this.seg.province ? '编码不完整：请补齐序号等码段' : '请先选择行政区划（省级）' })
      }
      // 类型与场景
      if (this.meta.typeMode === 'fixed') {
        list.push({ t: this.seg.type === this.meta.fixedType ? 'ok' : 'bad', text: `类型 ${this.seg.type} ${this.seg.type === this.meta.fixedType ? '与场景一致' : '与场景不符'}` })
      } else if (this.meta.typeMode === 'platform') {
        const ok = /^\d{3}$/.test(this.seg.type) && this.seg.type >= '200' && this.seg.type <= '211'
        list.push({ t: ok ? 'ok' : 'bad', text: ok ? `类型 ${this.seg.type}（${this.typeName}）属于平台设备 200–211` : '平台类型应为 200–211' })
      } else {
        const ok = /^\d{3}$/.test(this.seg.type) && this.seg.type >= '111' && this.seg.type <= '143'
        list.push({ t: ok ? 'ok' : 'bad', text: ok ? `类型 ${this.seg.type}（${this.typeName}）属于设备/通道 111–143` : '设备/通道类型应为 111–143' })
      }
      // 行业/网络
      if (this.canInherit && this.inherit) {
        list.push({ t: 'ok', text: `行业 / 网络继承平台：${this.seg.industry} / ${this.seg.network}` })
      } else if (this.dicts.industry.length) {
        const ok = this.dicts.industry.some((o) => o.code === this.seg.industry) && this.dicts.network.some((o) => o.code === this.seg.network)
        list.push({ t: ok ? 'ok' : 'bad', text: ok ? `行业 / 网络在国标字典内：${this.industryName} / ${this.networkName}` : '行业或网络标识不在国标字典内' })
      }
      list.push({ t: 'info', text: '唯一性由后端保存时统一查重（平台 / 分组 / 设备 / 通道 / 映射）' })
      return list
    }
  },
  watch: {
    computedCode(v) {
      // 默认继承平台前缀 / 字典默认值等自动推导出的编号也要回传给父组件
      if (v === this.value) return
      this.$emit('input', v || '')
      this.$emit('valid-change', this.valid)
    },
    value(v) {
      // 自己 emit 出去再回流的值（与 computedCode 一致）不重复解析；外部赋值才重新解析。
      if (v === this.computedCode) return
      this.syncFromValue(v)
    },
    scene() {
      this.syncFromValue(this.value)
    },
    platformCode(v, old) {
      // 平台编号异步到达：当前还没选值且允许继承时，套用平台前缀
      if (!old && v && !this.value) this.syncFromValue('')
    },
    'seg.province'(v) {
      if (v) this.loadCities(v)
    },
    'seg.city'(v) {
      if (v) this.loadDistricts(v)
    }
  },
  created() {
    this.loadDicts()
    this.loadProvinces()
    this.syncFromValue(this.value)
  },
  methods: {
    loadDicts() {
      getGBCodeDicts()
        .then((d) => {
          this.dicts = {
            industry: (d && d.industry) || [],
            network: (d && d.network) || [],
            scenes: (d && d.scenes) || []
          }
          if (!this.seg.type) {
            this.seg.type = this.meta.typeMode === 'fixed' ? this.meta.fixedType : (this.sceneTypes[0] ? this.sceneTypes[0].code : '')
          }
        })
        .catch(() => {})
    },
    loadProvinces() {
      civilChildren('').then((d) => { this.provinces = (d && d.list) || [] }).catch(() => {})
    },
    loadCities(province) {
      civilChildren(province).then((d) => { this.cities = (d && d.list) || [] }).catch(() => { this.cities = [] })
    },
    loadDistricts(city) {
      civilChildren(city).then((d) => { this.districts = (d && d.list) || [] }).catch(() => { this.districts = [] })
    },
    emptySeg() {
      const defaultType = this.meta.typeMode === 'fixed'
        ? this.meta.fixedType
        : (this.meta.typeMode === 'platform' ? '200' : '132')
      return { province: '', city: '', district: '', unit: '00', industry: '00', type: defaultType, network: '0', seq: '000001' }
    },
    applyPlatformPrefix() {
      const pc = this.platformCode || ''
      if (!/^\d{20}$/.test(pc)) return
      const center = pc.slice(0, 8)
      this.seg.province = center.slice(0, 2)
      this.seg.city = center.slice(2, 4) === '00' ? '' : center.slice(0, 4)
      this.seg.district = center.slice(4, 6) === '00' ? '' : center.slice(0, 6)
      this.seg.unit = center.slice(6, 8)
      this.seg.industry = pc.slice(8, 10)
      this.seg.network = pc.slice(13, 14)
    },
    syncFromValue(v) {
      this.seg = this.emptySeg()
      this.autoSeq = false
      this.inherit = false
      this.active = this.meta.typeMode === 'fixed' ? 'seq' : 'type'
      if (/^\d{20}$/.test(v || '')) {
        const center = v.slice(0, 8)
        this.seg.province = center.slice(0, 2)
        this.seg.city = center.slice(2, 4) === '00' ? '' : center.slice(0, 4)
        this.seg.district = center.slice(4, 6) === '00' ? '' : center.slice(0, 6)
        this.seg.unit = center.slice(6, 8)
        this.seg.industry = v.slice(8, 10)
        this.seg.type = v.slice(10, 13)
        this.seg.network = v.slice(13, 14)
        this.seg.seq = v.slice(14, 20)
        if (this.canInherit && v.slice(0, 10) === this.platformCode.slice(0, 10) && v.slice(13, 14) === this.platformCode.slice(13, 14)) {
          this.inherit = true
        }
      } else {
        if (this.canInherit) {
          this.inherit = true
          this.applyPlatformPrefix()
        }
        if (this.isGroupScene && this.allowAutoSeq && this.autoSeqDefault) {
          this.autoSeq = true
        }
      }
      // 载入当前选中层级的选项（用于名称回显）
      if (this.seg.province) this.loadCities(this.seg.province)
      if (this.seg.city) this.loadDistricts(this.seg.city)
    },
    isLocked(key) {
      if (this.meta.typeMode === 'fixed' && key === 'type') return true
      if (this.canInherit && this.inherit && ['province', 'city', 'district', 'unit', 'industry', 'network'].includes(key)) return true
      return false
    },
    onInheritChange(checked) {
      if (checked) {
        this.applyPlatformPrefix()
        if (this.active !== 'seq' && this.active !== 'type') this.active = 'seq'
        if (this.isGroupScene && this.allowAutoSeq && this.autoSeqDefault) this.autoSeq = true
      } else if (this.isGroupScene) {
        this.autoSeq = false
      }
      this.emitChange()
    },
    onCivilChange(code) {
      if (this.active === 'province') {
        this.seg.province = code || ''
        this.seg.city = ''
        this.seg.district = ''
        this.cities = []
        this.districts = []
      } else if (this.active === 'city') {
        this.seg.city = code || ''
        this.seg.district = ''
        this.districts = []
      } else {
        this.seg.district = code || ''
      }
      this.emitChange()
    },
    onUnitInput(v) {
      this.seg.unit = v.replace(/\D/g, '').slice(0, 2).padStart(2, '0')
      this.emitChange()
    },
    onSegPick(key, code) {
      this.$set(this.seg, key, code)
      this.emitChange()
    },
    onSeqInput(v) {
      this.seg.seq = v.replace(/\D/g, '').slice(0, 6)
      this.emitChange()
    },
    onAutoSeqChange(v) {
      if (v) this.seg.seq = '000001'
      this.emitChange()
    },
    emitChange() {
      const code = this.computedCode
      this.$emit('input', code)
      this.$emit('valid-change', this.valid)
    },
    checkIcon(t) {
      return { ok: 'el-icon-circle-check', bad: 'el-icon-circle-close', warn: 'el-icon-warning', info: 'el-icon-info' }[t] || 'el-icon-info'
    }
  }
}
</script>

<style lang="scss" scoped>
@import '@/styles/variables.scss';

.gb-code-builder { font-size: $fontSizeSm; }
.inherit-row {
  display: flex;
  align-items: center;
  gap: $space2;
  margin-bottom: $space2;
}
.code-strip {
  display: flex;
  border: 1px solid $borderStrong;
  border-radius: $radiusSm;
  overflow: hidden;
  background: $surface;
}
.code-cell {
  position: relative;
  flex: 1;
  min-width: 0;
  padding: 8px 2px 6px;
  text-align: center;
  cursor: pointer;
  border-right: 1px solid $borderColor;
  transition: background 0.15s;
  &:last-child { border-right: none; }
  &:hover { background: $hoverBg; }
  &.active { background: $activeBg; box-shadow: inset 0 -3px 0 $brandBlue; }
  &.locked { background: $pageBg; .val { color: $textSub; } }
  .val {
    display: block;
    overflow: hidden;
    font-family: $fontFamily;
    font-variant-numeric: tabular-nums;
    font-size: 14px;
    font-weight: 600;
    letter-spacing: 0;
    color: $textMain;
  }
  .lab { display: block; font-size: 11px; color: $textHint; white-space: nowrap; }
  .lock { position: absolute; top: 3px; right: 4px; font-size: 11px; color: $textHint; }
}
.decoded {
  margin-top: $space2;
  padding: 7px 10px;
  background: $pageBg;
  border: 1px solid $borderColor;
  border-radius: $radiusSm;
  font-size: $fontSizeXs;
  color: $textSub;
  line-height: 1.8;
  b { color: $textMain; }
}
.editor {
  margin-top: $space3;
  border: 1px solid $borderColor;
  border-radius: $radiusSm;
  overflow: hidden;
}
.editor-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: $space2;
  padding: 8px 12px;
  background: $pageBg;
  border-bottom: 1px solid $borderColor;
  .ttl { font-weight: 600; color: $textMain; }
  .hint { margin-left: $space2; font-size: $fontSizeXs; color: $textHint; }
}
.editor-body { padding: 10px 12px; }
.lock-note {
  padding: 8px 10px;
  background: #FEF7E0;
  border: 1px solid #FDE293;
  border-radius: $radiusSm;
  color: #7A5B00;
  font-size: $fontSizeXs;
  line-height: 1.7;
}
.seq-row {
  display: flex;
  align-items: center;
  gap: $space3;
  flex-wrap: wrap;
}
.tip-text { color: $textHint; font-size: $fontSizeXs; }
.checks {
  margin-top: $space3;
  padding: 8px 10px;
  border: 1px dashed $borderColor;
  border-radius: $radiusSm;
  background: $pageBg;
}
.chk {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  padding: 2px 0;
  font-size: $fontSizeXs;
  line-height: 1.6;
  color: $textSub;
  i { margin-top: 3px; }
  &.ok i { color: $brandGreen; }
  &.bad { color: #B3261E; i { color: $brandRed; } }
  &.warn i { color: #C58A00; }
  &.info i { color: $brandBlue; }
}
</style>
