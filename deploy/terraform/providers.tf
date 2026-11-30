terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "~> 3.117"
    }
  }
}

provider "azurerm" {
  features {}

  # Skip the startup registration of every Azure service: it hangs on
  # restricted subscriptions (Azure for Students). Register a missing one
  # once with: az provider register --namespace Microsoft.<Name>
  skip_provider_registration = true
}
