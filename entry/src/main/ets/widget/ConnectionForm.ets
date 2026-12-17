import { formBindingData, FormExtensionAbility, formInfo, formProvider } from '@kit.FormKit'
import { Want } from '@kit.AbilityKit'
import { cardData } from './Status'

export default class ConnectionForm extends FormExtensionAbility {
  onAddForm(want: Want): formBindingData.FormBindingData {
    return cardData(this.context.filesDir)
  }

  onUpdateForm(formId: string): void {
    formProvider.updateForm(formId, cardData(this.context.filesDir)).catch(() => {})
  }

  onAcquireFormState(want: Want): formInfo.FormState {
    return formInfo.FormState.READY
  }
}
