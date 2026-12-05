from nopacs.v1 import scope_pb2 as _scope_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class SettingForm(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SETTING_FORM_UNSPECIFIED: _ClassVar[SettingForm]
    SETTING_FORM_TEXT: _ClassVar[SettingForm]
    SETTING_FORM_DURATION: _ClassVar[SettingForm]
    SETTING_FORM_SIZE: _ClassVar[SettingForm]
    SETTING_FORM_COUNT: _ClassVar[SettingForm]
    SETTING_FORM_BOOL: _ClassVar[SettingForm]
    SETTING_FORM_PERCENT: _ClassVar[SettingForm]
    SETTING_FORM_CHOICE: _ClassVar[SettingForm]
    SETTING_FORM_LIST: _ClassVar[SettingForm]
    SETTING_FORM_LINES: _ClassVar[SettingForm]
    SETTING_FORM_NETWORKS: _ClassVar[SettingForm]

class SettingSource(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SETTING_SOURCE_UNSPECIFIED: _ClassVar[SettingSource]
    SETTING_SOURCE_BUILT_IN: _ClassVar[SettingSource]
    SETTING_SOURCE_INSTALLATION: _ClassVar[SettingSource]
    SETTING_SOURCE_TENANT: _ClassVar[SettingSource]
SETTING_FORM_UNSPECIFIED: SettingForm
SETTING_FORM_TEXT: SettingForm
SETTING_FORM_DURATION: SettingForm
SETTING_FORM_SIZE: SettingForm
SETTING_FORM_COUNT: SettingForm
SETTING_FORM_BOOL: SettingForm
SETTING_FORM_PERCENT: SettingForm
SETTING_FORM_CHOICE: SettingForm
SETTING_FORM_LIST: SettingForm
SETTING_FORM_LINES: SettingForm
SETTING_FORM_NETWORKS: SettingForm
SETTING_SOURCE_UNSPECIFIED: SettingSource
SETTING_SOURCE_BUILT_IN: SettingSource
SETTING_SOURCE_INSTALLATION: SettingSource
SETTING_SOURCE_TENANT: SettingSource

class SettingDefinition(_message.Message):
    __slots__ = ("name", "form", "default_value", "minimum", "maximum", "choices", "has_off_value", "off_value", "off_meaning", "tenant_override", "set_by_installation", "tenant_only", "secret", "meaning", "installation_value", "installation_value_set", "tenant_value", "tenant_value_set", "source", "refused_to_masked")
    NAME_FIELD_NUMBER: _ClassVar[int]
    FORM_FIELD_NUMBER: _ClassVar[int]
    DEFAULT_VALUE_FIELD_NUMBER: _ClassVar[int]
    MINIMUM_FIELD_NUMBER: _ClassVar[int]
    MAXIMUM_FIELD_NUMBER: _ClassVar[int]
    CHOICES_FIELD_NUMBER: _ClassVar[int]
    HAS_OFF_VALUE_FIELD_NUMBER: _ClassVar[int]
    OFF_VALUE_FIELD_NUMBER: _ClassVar[int]
    OFF_MEANING_FIELD_NUMBER: _ClassVar[int]
    TENANT_OVERRIDE_FIELD_NUMBER: _ClassVar[int]
    SET_BY_INSTALLATION_FIELD_NUMBER: _ClassVar[int]
    TENANT_ONLY_FIELD_NUMBER: _ClassVar[int]
    SECRET_FIELD_NUMBER: _ClassVar[int]
    MEANING_FIELD_NUMBER: _ClassVar[int]
    INSTALLATION_VALUE_FIELD_NUMBER: _ClassVar[int]
    INSTALLATION_VALUE_SET_FIELD_NUMBER: _ClassVar[int]
    TENANT_VALUE_FIELD_NUMBER: _ClassVar[int]
    TENANT_VALUE_SET_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    REFUSED_TO_MASKED_FIELD_NUMBER: _ClassVar[int]
    name: str
    form: SettingForm
    default_value: str
    minimum: str
    maximum: str
    choices: _containers.RepeatedScalarFieldContainer[str]
    has_off_value: bool
    off_value: str
    off_meaning: str
    tenant_override: bool
    set_by_installation: bool
    tenant_only: bool
    secret: bool
    meaning: str
    installation_value: str
    installation_value_set: bool
    tenant_value: str
    tenant_value_set: bool
    source: SettingSource
    refused_to_masked: bool
    def __init__(self, name: _Optional[str] = ..., form: _Optional[_Union[SettingForm, str]] = ..., default_value: _Optional[str] = ..., minimum: _Optional[str] = ..., maximum: _Optional[str] = ..., choices: _Optional[_Iterable[str]] = ..., has_off_value: _Optional[bool] = ..., off_value: _Optional[str] = ..., off_meaning: _Optional[str] = ..., tenant_override: _Optional[bool] = ..., set_by_installation: _Optional[bool] = ..., tenant_only: _Optional[bool] = ..., secret: _Optional[bool] = ..., meaning: _Optional[str] = ..., installation_value: _Optional[str] = ..., installation_value_set: _Optional[bool] = ..., tenant_value: _Optional[str] = ..., tenant_value_set: _Optional[bool] = ..., source: _Optional[_Union[SettingSource, str]] = ..., refused_to_masked: _Optional[bool] = ...) -> None: ...

class ListSettingDefinitionsRequest(_message.Message):
    __slots__ = ("scope",)
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    scope: _scope_pb2.Scope
    def __init__(self, scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ...) -> None: ...

class ListSettingDefinitionsResponse(_message.Message):
    __slots__ = ("definitions",)
    DEFINITIONS_FIELD_NUMBER: _ClassVar[int]
    definitions: _containers.RepeatedCompositeFieldContainer[SettingDefinition]
    def __init__(self, definitions: _Optional[_Iterable[_Union[SettingDefinition, _Mapping]]] = ...) -> None: ...

class Setting(_message.Message):
    __slots__ = ("name", "scope", "value", "source")
    NAME_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    name: str
    scope: _scope_pb2.Scope
    value: str
    source: SettingSource
    def __init__(self, name: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., value: _Optional[str] = ..., source: _Optional[_Union[SettingSource, str]] = ...) -> None: ...

class GetSettingRequest(_message.Message):
    __slots__ = ("name", "scope")
    NAME_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    name: str
    scope: _scope_pb2.Scope
    def __init__(self, name: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ...) -> None: ...

class GetSettingResponse(_message.Message):
    __slots__ = ("setting",)
    SETTING_FIELD_NUMBER: _ClassVar[int]
    setting: Setting
    def __init__(self, setting: _Optional[_Union[Setting, _Mapping]] = ...) -> None: ...

class SetSettingRequest(_message.Message):
    __slots__ = ("setting",)
    SETTING_FIELD_NUMBER: _ClassVar[int]
    setting: Setting
    def __init__(self, setting: _Optional[_Union[Setting, _Mapping]] = ...) -> None: ...

class SetSettingResponse(_message.Message):
    __slots__ = ("setting",)
    SETTING_FIELD_NUMBER: _ClassVar[int]
    setting: Setting
    def __init__(self, setting: _Optional[_Union[Setting, _Mapping]] = ...) -> None: ...

class UnsetSettingRequest(_message.Message):
    __slots__ = ("name", "scope")
    NAME_FIELD_NUMBER: _ClassVar[int]
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    name: str
    scope: _scope_pb2.Scope
    def __init__(self, name: _Optional[str] = ..., scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ...) -> None: ...

class UnsetSettingResponse(_message.Message):
    __slots__ = ("setting",)
    SETTING_FIELD_NUMBER: _ClassVar[int]
    setting: Setting
    def __init__(self, setting: _Optional[_Union[Setting, _Mapping]] = ...) -> None: ...

class ListSettingsRequest(_message.Message):
    __slots__ = ("scope", "page_size", "page_token")
    SCOPE_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    scope: _scope_pb2.Scope
    page_size: int
    page_token: str
    def __init__(self, scope: _Optional[_Union[_scope_pb2.Scope, _Mapping]] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ...) -> None: ...

class ListSettingsResponse(_message.Message):
    __slots__ = ("settings", "next_page_token")
    SETTINGS_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    settings: _containers.RepeatedCompositeFieldContainer[Setting]
    next_page_token: str
    def __init__(self, settings: _Optional[_Iterable[_Union[Setting, _Mapping]]] = ..., next_page_token: _Optional[str] = ...) -> None: ...
