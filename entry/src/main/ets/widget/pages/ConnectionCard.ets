const storage: LocalStorage = new LocalStorage()

@Entry(storage)
@Component
struct ConnectionCard {
  @LocalStorageProp('stateText') stateText: string = 'VPN 连接'
  @LocalStorageProp('stamp') stamp: string = '点按查看状态'
  @LocalStorageProp('actionText') actionText: string = '查看'
  @LocalStorageProp('destination') destination: string = 'devices'
  @LocalStorageProp('accent') accent: string = '#D2E8EE'

  build() {
    Column() {
      FormLink({ action: 'router', abilityName: 'EntryAbility', params: { weavePage: 'devices' } }) {
        Column({ space: 3 }) {
          Row({ space: 6 }) {
            Text($r('app.string.app_name')).fontSize(14).fontColor('#EBFAFC').maxLines(1)
              .fontWeight(FontWeight.Medium)
            Blank()
            Text('').width(9).height(9).borderRadius(5).backgroundColor(this.accent)
          }.width('100%')
          Blank()
          Text(this.stateText).fontSize(20).fontWeight(FontWeight.Bold).fontColor(this.accent).maxLines(1)
          Text(this.stamp).fontSize(11).fontColor('#A6C6CF').maxLines(1)
          Blank()
        }.width('100%').height('100%').alignItems(HorizontalAlign.Start)
      }.width('100%').layoutWeight(1)
      Row({ space: 6 }) {
        FormLink({ action: 'router', abilityName: 'EntryAbility', params: { weavePage: this.destination } }) {
          Text(this.actionText).fontSize(14).fontWeight(FontWeight.Medium).fontColor('#0C2E30')
            .backgroundColor('#6CE5C9').borderRadius(18).height(34).width('100%').textAlign(TextAlign.Center)
        }.layoutWeight(1)
        FormLink({ action: 'router', abilityName: 'EntryAbility', params: { weavePage: 'exit' } }) {
          Text('出口').fontSize(14).fontColor('#EBFAFC').backgroundColor('#27515B')
            .borderRadius(18).height(34).width('100%').textAlign(TextAlign.Center)
        }.layoutWeight(1)
      }.width('100%')
    }.width('100%').height('100%').padding(14).backgroundColor('#102D37')
  }
}
